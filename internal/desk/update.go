package desk

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"sync"
	"time"

	"omnikvm/internal/update"
)

type updateSource interface {
	Latest(context.Context, string) (string, error)
	Download(context.Context, string, string, func(int)) (string, string, error)
}

type updateStatus struct {
	Current  string `json:"current"`
	Latest   string `json:"latest"`
	Phase    string `json:"phase"`
	Auto     bool   `json:"auto"`
	Progress int    `json:"progress"`
	Message  string `json:"message,omitempty"`
}

// All mutable state below is guarded by App.mu. HTTP, filesystem operations,
// privilege prompts and native installers never hold that lock.
type updater struct {
	status      updateStatus
	source      updateSource
	install     func(string, string, string) error
	job         context.Context
	cancel      context.CancelFunc
	started     sync.Once
	countdown   time.Duration
	installDone chan struct{}
	nextCheck   time.Time
}

func newUpdater(version string, auto bool, source updateSource) *updater {
	return &updater{status: updateStatus{Current: version, Phase: "idle", Auto: auto}, source: source, install: update.Install, countdown: 10 * time.Second}
}

func (a *App) scheduleUpdates() {
	if a.updates == nil {
		return
	}
	a.updates.started.Do(func() {
		go func() {
			// Allow startup, paired reconnection and the first UI render to finish.
			timer := time.NewTimer(12 * time.Second)
			defer timer.Stop()
			for {
				select {
				case <-a.quit:
					return
				case <-timer.C:
					a.mu.Lock()
					if a.updates.status.Auto && a.updates.job == nil && !time.Now().Before(a.updates.nextCheck) {
						a.checkLocked(true)
					}
					delay := time.Until(a.updates.nextCheck)
					a.mu.Unlock()
					if delay <= 0 {
						delay = 6 * time.Hour
					}
					timer.Reset(delay)
				}
			}
		}()
	})
}

// Serialized with the other preference writes by App.ops.
func (a *App) updateAction(v action) error {
	u := a.updates
	if u == nil {
		return errors.New("开发构建不支持自动更新")
	}
	if v.Action == "update-auto" {
		p := a.prefs
		p.DisableUpdates = !v.Value
		if err := p.save(a.dir); err != nil {
			return err
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		a.prefs = p
		u.status.Auto = v.Value
		if !v.Value {
			u.cancelLocked()
		} else if u.job == nil {
			a.checkLocked(true)
		}
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if v.Action == "update-cancel" {
		u.cancelLocked()
		return nil
	}
	if u.job != nil {
		return errors.New("正在检查或下载更新")
	}
	a.checkLocked(u.status.Auto || v.Action == "update-install")
	return nil
}

func (u *updater) cancelLocked() {
	if u.cancel == nil || u.status.Phase == "installing" {
		return
	}
	u.cancel()
	u.job, u.cancel = nil, nil
	u.status.Phase, u.status.Progress, u.status.Message = "idle", 0, ""
	if u.status.Latest != "" && u.status.Latest != u.status.Current {
		u.status.Phase = "available"
	}
}

func (a *App) checkLocked(install bool) {
	select {
	case <-a.quit:
		return
	default:
	}
	u := a.updates
	ctx, cancel := context.WithCancel(context.Background())
	u.job, u.cancel = ctx, cancel
	u.nextCheck = time.Now().Add(6 * time.Hour)
	u.status.Phase, u.status.Message, u.status.Progress = "checking", "", 0
	go func() {
		defer cancel()
		err := a.fetchUpdate(ctx, install)
		a.mu.Lock()
		defer a.mu.Unlock()
		if u.job != ctx {
			return
		}
		if err != nil {
			u.status.Phase, u.status.Message = "error", err.Error()
		}
		u.job, u.cancel = nil, nil
	}()
}

func (a *App) fetchUpdate(ctx context.Context, install bool) error {
	u := a.updates
	latest, err := u.source.Latest(ctx, u.status.Current)
	if err != nil {
		return err
	}
	a.mu.Lock()
	if u.job != ctx {
		a.mu.Unlock()
		return nil
	}
	u.status.Latest = latest
	if latest == u.status.Current {
		u.status.Phase = "current"
		a.mu.Unlock()
		return nil
	}
	if !install {
		u.status.Phase = "available"
		a.mu.Unlock()
		return nil
	}
	u.status.Phase = "downloading"
	a.mu.Unlock()
	dir, err := os.MkdirTemp("", "OmniKVM-download-")
	if err != nil {
		return errors.New("无法创建更新缓存，请检查可用磁盘空间")
	}
	defer os.RemoveAll(dir)
	file, digest, err := u.source.Download(ctx, latest, dir, func(pc int) {
		a.mu.Lock()
		if u.job == ctx {
			u.status.Progress = pc
		}
		a.mu.Unlock()
	})
	if err != nil {
		return err
	}
	if !a.waitForUpdate(ctx) {
		return nil
	}
	err = u.install(file, latest, digest)
	os.RemoveAll(dir)
	// The waiting child or restart helper is now set up. A concurrent
	// user-initiated quit may finish safely, even if the install failed.
	close(u.installDone)
	if err != nil {
		a.ops.Lock()
		a.upgrading = false
		a.ops.Unlock()
		a.Resume()
		return err
	}
	a.native.QuitForUpdate()
	return nil
}

// A new activity resets the grace period. Recheck the transfer, window
// and keyboard owners together before committing to an installation.
func (a *App) waitForUpdate(ctx context.Context) bool {
	var deadline time.Time
	for {
		a.ops.Lock()
		a.mu.Lock()
		u := a.updates
		if u.job != ctx || ctx.Err() != nil {
			a.mu.Unlock()
			a.ops.Unlock()
			return false
		}
		// Lock in the same order as App.rebuild. The hook cannot start a
		// new handoff between the final check and suspending the route.
		a.router.mu.Lock()
		ready := a.updateReadyLocked(&deadline, time.Now())
		if ready {
			a.router.enabled = false
			a.upgrading = true
			a.running = false
			u.installDone = make(chan struct{})
			u.status.Phase, u.status.Message = "installing", ""
		}
		a.router.mu.Unlock()
		a.mu.Unlock()
		if ready {
			a.stop()
		}
		a.ops.Unlock()
		if ready {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(500 * time.Millisecond):
		}
	}
}

func (a *App) updateReadyLocked(deadline *time.Time, now time.Time) bool {
	u := a.updates
	u.status.Phase = "waiting"
	switch {
	case a.transfers != 0:
		u.status.Message = "正在传输文件，传输结束后自动更新。"
	case len(a.windows.sessions) > 0:
		u.status.Message = "关闭正在共享的浮窗后自动更新。"
	case a.inputOpen || a.router.active != "":
		u.status.Message = "键鼠回到主机后自动更新。"
	default:
		if deadline.IsZero() {
			*deadline = now.Add(u.countdown)
		}
		if !now.Before(*deadline) {
			return true
		}
		seconds := (deadline.Sub(now) + time.Second - 1) / time.Second
		u.status.Message = fmt.Sprintf("更新已就绪，%d 秒后安装并重启 OmniKVM。", seconds)
		return false
	}
	*deadline = time.Time{}
	return false
}

// Count the whole transfer, including an offer waiting for acceptance and
// client-to-client forwarding that never appears in the host's file history.
func (a *App) beginTransfer() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.running {
		return false
	}
	a.transfers++
	return true
}
func (a *App) endTransfer() {
	a.mu.Lock()
	a.transfers--
	a.mu.Unlock()
}
func (a *App) trackBulk(receive func(string, net.Conn)) func(string, net.Conn) {
	return func(id string, c net.Conn) {
		if !a.beginTransfer() {
			c.Close()
			return
		}
		defer a.endTransfer()
		receive(id, c)
	}
}
