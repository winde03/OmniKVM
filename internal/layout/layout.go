// Package layout maps between a virtual desk and absolute OS coordinates.
// Rectangles are half-open, so a screen at X with width W is flush with one
// beginning at X+W. The origin can be inside the desk on a multi-screen host.
package layout

import "omnikvm/internal/wire"

type Tile struct {
	Device   string      `json:"device"`
	Screen   wire.Screen `json:"screen"`
	X        int         `json:"x"`
	Y        int         `json:"y"`
	W        int         `json:"w"`
	H        int         `json:"h"`
	Rotation int         `json:"rotation"`
	Scale    int         `json:"scale"`
}

// Placement is keyed by "deviceID/screenID". Rotation is the absolute
// clockwise orientation on the desk. Native screen sizes are already rotated.
type Placement struct {
	X        int `json:"x"`
	Y        int `json:"y"`
	Rotation int `json:"rotation"`
	Scale    int `json:"scale"`
}

func angle(degrees int) int {
	return (degrees%360 + 360) % 360
}

func (t Tile) quarterTurns() int {
	return angle(t.Rotation-angle(t.Screen.Rotation)) / 90
}

func (t Tile) orientedSize() (int, int) {
	if t.quarterTurns()%2 != 0 {
		return t.Screen.H, t.Screen.W
	}
	return t.Screen.W, t.Screen.H
}

func placed(device string, s wire.Screen, p Placement) Tile {
	if p.Scale == 0 {
		p.Scale = 100
	}
	p.Scale = min(max(p.Scale, 25), 400)
	if p.Rotation%90 != 0 {
		p.Rotation = s.Rotation
	}
	t := Tile{Device: device, Screen: s, X: p.X, Y: p.Y, Rotation: angle(p.Rotation), Scale: p.Scale}
	w, h := t.orientedSize()
	t.W = max(1, (w*t.Scale+50)/100)
	t.H = max(1, (h*t.Scale+50)/100)
	return t
}

// Each display has its own position on the desk. Keep Screen in the OS
// coordinate space, even after a host display is moved on the desk.
func Build(host wire.Device, peers []wire.Device, saved map[string]Placement) []Tile {
	tiles := make([]Tile, 0, len(host.Screens)+len(peers))
	for _, s := range host.Screens {
		if s.W > 0 && s.H > 0 {
			x, y := s.X, s.Y
			if p, ok := saved[host.ID+"/"+s.ID]; ok {
				x, y = p.X, p.Y
			}
			tiles = append(tiles, placed(host.ID, s, Placement{X: x, Y: y, Rotation: s.Rotation}))
		}
	}
	localCount := len(tiles)
	// Reserve all user-defined positions before placing new devices.
	for _, d := range peers {
		for _, s := range d.Screens {
			if p, ok := saved[d.ID+"/"+s.ID]; ok && s.W > 0 && s.H > 0 {
				tiles = append(tiles, placed(d.ID, s, p))
			}
		}
	}
	for _, d := range peers {
		for _, s := range d.Screens {
			if _, ok := saved[d.ID+"/"+s.ID]; ok || s.W < 1 || s.H < 1 {
				continue
			}
			t := placed(d.ID, s, Placement{Rotation: s.Rotation})
			if len(tiles) > 0 {
				position(&t, tiles, localCount, d.OS == "darwin")
			}
			tiles = append(tiles, t)
		}
	}
	return tiles
}

// Put PCs to the right of the rightmost host screen and Macs below the
// middle host screen. Try the other exposed edges if a taller portrait
// monitor or a previously positioned peer gets in the way.
func position(t *Tile, tiles []Tile, localCount int, below bool) {
	locals := tiles[:max(1, localCount)]
	left, right := locals[0].X, locals[0].X+locals[0].W
	for _, a := range locals {
		left, right = min(left, a.X), max(right, a.X+a.W)
	}
	center := left + (right-left)/2
	var best int
	found := false
	for i, a := range tiles {
		// If centered placement would overlap an adjacent portrait
		// panel, align either end of this edge before trying another.
		margin := a.H - t.H
		score := abs(a.X + a.W - right)
		if below {
			margin = a.W - t.W
			score = abs(a.X + a.W/2 - center)
		}
		if i >= localCount {
			// Prefer direct connections to the host when possible.
			score += 1 << 28
		}
		for _, offset := range [...]int{margin / 2, 0, margin} {
			candidate := *t
			candidate.X, candidate.Y = a.X+a.W, a.Y+offset
			if below {
				candidate.X, candidate.Y = a.X+offset, a.Y+a.H
			}
			cost := score + abs(offset-margin/2)
			if (!found || cost < best) && free(candidate, tiles) {
				*t, best, found = candidate, cost, true
			}
		}
	}
}

func free(t Tile, tiles []Tile) bool {
	for _, a := range tiles {
		if t.X < a.X+a.W && a.X < t.X+t.W && t.Y < a.Y+a.H && a.Y < t.Y+t.H {
			return false
		}
	}
	return true
}

func abs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}
