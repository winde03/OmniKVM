package desk

import (
	"encoding/json"
	"errors"
	"omnikvm/internal/layout"
	"omnikvm/internal/window"
	"os"
	"path/filepath"
)

type preferences struct {
	Game      window.Game `json:"game"`
	GameStart bool        `json:"gameStart"`
	// Older versions saved the last role but had no separate stop flag.
	DisableUpdates bool                        `json:"disableUpdates,omitempty"`
	Paused         bool                        `json:"paused"`
	Role           string                      `json:"role"`
	Settings       Settings                    `json:"settings"`
	Positions      map[string]layout.Placement `json:"positions"`
}

func readConfig(dir string) (preferences, error) {
	p := preferences{Game: window.DefaultGame(), Settings: Settings{Map: true}, Positions: map[string]layout.Placement{}}
	b, err := os.ReadFile(filepath.Join(dir, "options.json"))
	if errors.Is(err, os.ErrNotExist) {
		return p, nil
	}
	if err != nil {
		return p, err
	}
	if err = json.Unmarshal(b, &p); err != nil {
		return p, err
	}
	if !p.Game.Valid() {
		p.Game = window.DefaultGame()
		p.GameStart = false
	}
	if p.Positions == nil {
		p.Positions = map[string]layout.Placement{}
	}
	return p, nil
}
func (p preferences) save(dir string) error {
	data, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, "opts-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), filepath.Join(dir, "options.json"))
}
