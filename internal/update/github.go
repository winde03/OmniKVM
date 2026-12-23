// Package update downloads signed OmniKVM releases. No peer or web panel
// can supply a URL, executable path, version or verification key.
package update

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"omnikvm/internal/update/feed"
)

// Version is injected by scripts/build.sh. A development build never
// replaces itself with a binary from a public repository.
var Version string

const releasesURL = "https://api.github.com/repos/" + feed.Repository + "/releases?per_page=100"

var errNetwork = errors.New("无法连接 GitHub，请检查网络后重试")
var errMissing = errors.New("该版本尚未提供完整的更新文件，请稍后重试")
var errStorage = errors.New("无法保存更新，请检查磁盘空间和文件夹权限")

type Client struct {
	client *http.Client
	system string
	public string
}

func NewClient() *Client {
	return &Client{client: &http.Client{
		Timeout: 10 * time.Minute,
		CheckRedirect: func(r *http.Request, via []*http.Request) error {
			if len(via) > 4 || r.URL.Scheme != "https" || r.URL.User != nil {
				return errNetwork
			}
			switch r.URL.Host {
			case "github.com", "release-assets.githubusercontent.com", "objects.githubusercontent.com":
				return nil
			}
			return errNetwork
		},
	}, system: runtime.GOOS, public: feed.PublicKey}
}

func (c *Client) get(ctx context.Context, url string, limit int64) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return nil, errNetwork
	}
	req.Header.Set("User-Agent", "OmniKVM-Updater")
	if url == releasesURL {
		req.Header.Set("Accept", "application/vnd.github+json")
	}
	r, err := c.client.Do(req)
	if err != nil {
		return nil, errNetwork
	}
	if r.StatusCode == 200 && r.ContentLength <= limit {
		return r, nil
	}
	r.Body.Close()
	switch r.StatusCode {
	case 403, 429:
		return nil, errors.New("GitHub 暂时限制访问，请稍后重试")
	case 404:
		return nil, errMissing
	case 200:
		return nil, feed.ErrInvalid
	}
	return nil, errNetwork
}

func (c *Client) read(ctx context.Context, url string, max int64) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	r, err := c.get(ctx, url, max)
	if err != nil {
		return nil, err
	}
	defer r.Body.Close()
	b, err := io.ReadAll(io.LimitReader(r.Body, max+1))
	if err != nil {
		return nil, errNetwork
	}
	if int64(len(b)) > max {
		return nil, feed.ErrInvalid
	}
	return b, nil
}

// The repository publishes preview builds. GitHub's /latest endpoint
// omits those releases. Compare numeric components rather than timestamps.
func (c *Client) Latest(ctx context.Context, current string) (string, error) {
	best, ok := feed.Parse(current)
	if !ok {
		return "", feed.ErrInvalid
	}
	b, err := c.read(ctx, releasesURL, 8<<20)
	if err != nil {
		return "", err
	}
	var list []struct {
		Tag   string `json:"tag_name"`
		Draft bool   `json:"draft"`
	}
	if json.Unmarshal(b, &list) != nil {
		return "", errNetwork
	}
	found := false
	for _, r := range list {
		if r.Draft || !strings.HasPrefix(r.Tag, "v") {
			continue
		}
		v, ok := feed.Parse(r.Tag[1:])
		if !ok {
			continue
		}
		found = true
		if slices.Compare(v[:], best[:]) > 0 {
			current, best = r.Tag[1:], v
		}
	}
	if !found {
		return "", errMissing
	}
	return current, nil
}

type progressReader struct {
	io.Reader
	total, done int64
	notify      func(int)
	last        int
}

func (r *progressReader) Read(p []byte) (int, error) {
	n, e := r.Reader.Read(p)
	r.done += int64(n)
	// 100% is reserved for the verified file.
	if pc := min(99, int(r.done*100/r.total)); pc > r.last {
		r.last = pc
		r.notify(pc)
	}
	return n, e
}

// Download into a new private staging directory owned by the caller.
// Validate the manifest *before* fetching any executable bytes.
func (c *Client) Download(ctx context.Context, version, dir string, notify func(int)) (string, string, error) {
	if _, ok := feed.Parse(version); !ok {
		return "", "", feed.ErrInvalid
	}
	base := "https://github.com/" + feed.Repository + "/releases/download/v" + version + "/"
	data, err := c.read(ctx, base+feed.Metadata, 8192)
	if err != nil {
		return "", "", err
	}
	rel, err := feed.Verify(data, version, c.public)
	if err != nil {
		return "", "", err
	}
	name, want := feed.Mac, rel.Mac
	if c.system == "windows" {
		name, want = feed.Windows, rel.Windows
	} else if c.system != "darwin" {
		return "", "", errMissing
	}
	r, err := c.get(ctx, base+name, want.Size)
	if err != nil {
		return "", "", err
	}
	defer r.Body.Close()
	if r.ContentLength >= 0 && r.ContentLength != want.Size {
		return "", "", feed.ErrInvalid
	}
	file := filepath.Join(dir, name)
	f, err := os.OpenFile(file, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return "", "", errStorage
	}
	src := &progressReader{Reader: io.LimitReader(r.Body, want.Size+1), total: want.Size, notify: notify}
	got, err := feed.Inspect(io.TeeReader(src, f))
	closeErr := f.Close()
	if err != nil || closeErr != nil || got != want || ctx.Err() != nil {
		os.Remove(file)
		if closeErr != nil || errors.Is(err, os.ErrPermission) {
			return "", "", errStorage
		}
		if err != nil && !errors.Is(err, feed.ErrInvalid) {
			return "", "", errNetwork
		}
		return "", "", feed.ErrInvalid
	}
	notify(100)
	return file, want.SHA256, nil
}
