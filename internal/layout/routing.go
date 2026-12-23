package layout

import "omnikvm/internal/wire"

// oriented and native are exact inverses on the native pixel grid. Only
// intersections between tiles go via scaled virtual desk coordinates.
func (t Tile) oriented(x, y int) (int, int) {
	s := t.Screen
	x, y = x-s.X, y-s.Y
	switch t.quarterTurns() {
	case 1:
		return s.H - 1 - y, x
	case 2:
		return s.W - 1 - x, s.H - 1 - y
	case 3:
		return y, s.W - 1 - x
	}
	return x, y
}

func (t Tile) native(x, y int) (int, int) {
	s := t.Screen
	switch t.quarterTurns() {
	case 1:
		x, y = y, s.H-1-x
	case 2:
		x, y = s.W-1-x, s.H-1-y
	case 3:
		x, y = s.W-1-y, x
	}
	return x + s.X, y + s.Y
}

func containing(tiles []Tile, device string, x, y int) int {
	for i := range tiles {
		t := &tiles[i]
		s := &t.Screen
		if t.Device == device && x >= s.X && x < s.X+s.W && y >= s.Y && y < s.Y+s.H {
			return i
		}
	}
	return -1
}

func limit(x, size int) int {
	return min(max(x, 0), size-1)
}

// Proportional mapping pins both ends, avoiding dead strips at different scales.
func project(x, source, dest int) int {
	if source <= 1 {
		return 0
	}
	return (x*(dest-1) + (source-1)/2) / (source - 1)
}

// down=true transposes both axes. This makes the exact same interval tests
// applicable to all four sides, including rotated and negative-origin screens.
func (t Tile) axes(down bool) (u, v, width, height, nw, nh int) {
	nw, nh = t.orientedSize()
	if down {
		return t.Y, t.X, t.H, t.W, nh, nw
	}
	return t.X, t.Y, t.W, t.H, nw, nh
}

// edgePixel converts a point along an oriented edge to OS coordinates.
// inset 0 is the last pixel on this display, -1 the very next pixel beyond
// it. In particular, dragging the tile never moves a native seam.
func (t Tile) edgePixel(down, positive bool, along, inset int) (int, int) {
	_, _, _, _, span, _ := t.axes(down)
	if positive {
		inset = span - 1 - inset
	}
	if down {
		return t.native(along, inset)
	}
	return t.native(inset, along)
}

// cross finds the nearest facing edge covering the motion's intersection
// point. Exact adjacency is required with clamp. Without it, one may cross
// empty space in a straight line but never jump diagonally or across overlaps.
func cross(tiles []Tile, i int, down, positive, clamp bool, along int) (int, int, int) {
	// An adjacent display on this computer owns the overlapping part
	// of the edge even if the user placed a peer there in the diagram.
	src := tiles[i]
	outX, outY := src.edgePixel(down, positive, along, -1)
	if local := containing(tiles, src.Device, outX, outY); local >= 0 {
		return local, outX, outY
	}
	u, v, w, h, _, nh := src.axes(down)
	line := v + project(along, nh, h)
	found, best := -1, 0
	for j := range tiles {
		if i == j {
			continue
		}
		a, b, c, d, _, _ := tiles[j].axes(down)
		if line < b || line >= b+d {
			continue
		}
		gap := u - (a + c)
		if positive {
			gap = a - (u + w)
		}
		if gap < 0 || (clamp && gap > 0) || (found >= 0 && gap >= best) {
			continue
		}
		found, best = j, gap
		if gap == 0 {
			break
		}
	}
	// A diagram tile on the same computer can occlude an edge, but
	// cannot create an artificial connection between local monitors.
	if found < 0 || tiles[found].Device == src.Device {
		return -1, 0, 0
	}
	dest := tiles[found]
	_, b, _, d, _, nh := dest.axes(down)
	offset := project(line-b, d, nh)
	// Reserve native seams at the other end too. Otherwise crossing
	// back over the very same pixel would lead to a third display.
	outX, outY = dest.edgePixel(down, !positive, offset, -1)
	if containing(tiles, dest.Device, outX, outY) >= 0 {
		return -1, 0, 0
	}
	x, y := dest.edgePixel(down, !positive, offset, 0)
	return found, x, y
}

func atEdge(pos, size, delta int) bool {
	return delta < 0 && pos <= 0 || delta > 0 && pos >= size-1
}

// DropTo checks the actual release pixel, even if the last movement was
// parallel to the edge. As for ordinary handoffs, native seams take priority.
func DropTo(tiles []Tile, from, to string, x, y int, clamp bool) (wire.Event, bool) {
	i := containing(tiles, from, x, y)
	if i < 0 || from == to {
		return wire.Event{}, false
	}
	t := tiles[i]
	x, y = t.oriented(x, y)
	w, h := t.orientedSize()
	for _, delta := range [][2]int{{-1, 0}, {1, 0}, {0, -1}, {0, 1}} {
		dx, dy := delta[0], delta[1]
		if !atEdge(x, w, dx) && !atEdge(y, h, dy) {
			continue
		}
		j, a, b := boundary(tiles, i, x, y, dx, dy, w, h, clamp)
		if j >= 0 && tiles[j].Device == to {
			return wire.Event{Kind: "move", X: a, Y: b, DX: dx, DY: dy}, true
		}
	}
	return wire.Event{}, false
}

// Enter only reports a handoff to another computer. Local motion,
// including a complete crossing already performed by the OS, passes through.
func Enter(tiles []Tile, hostID string, e wire.Event, clamp bool) (string, int, int, bool) {
	if e.Kind != "" && e.Kind != "move" {
		return "", 0, 0, false
	}
	i := containing(tiles, hostID, e.X-e.DX, e.Y-e.DY)
	if i < 0 {
		i = containing(tiles, hostID, e.X, e.Y)
		if i < 0 {
			return "", 0, 0, false
		}
	}
	t := tiles[i]
	x, y := t.oriented(e.X, e.Y)
	w, h := t.orientedSize()
	if !atEdge(x, w, e.DX) && !atEdge(y, h, e.DY) {
		return "", 0, 0, false
	}
	if (x < 0 || x >= w || y < 0 || y >= h) && containing(tiles, hostID, e.X, e.Y) >= 0 {
		return "", 0, 0, false
	}
	j, a, b := boundary(tiles, i, x-e.DX, y-e.DY, e.DX, e.DY, w, h, clamp)
	if j < 0 || tiles[j].Device == hostID {
		return "", 0, 0, false
	}
	return tiles[j].Device, a, b, true
}

// A fast diagonal motion can cross multiple neighbors. Sample the segment
// at the first edge it reaches, including on a host with a virtual layout.
func boundary(tiles []Tile, i, x, y, dx, dy, w, h int, clamp bool) (int, int, int) {
	nx, ny := limit(x+dx, w), limit(y+dy, h)
	hitX, hitY := atEdge(nx, w, dx), atEdge(ny, h, dy)
	vertical := !hitX || (hitY && abs(ny-y)*abs(dx) < abs(nx-x)*abs(dy))
	for range 2 {
		if vertical && hitY {
			along := limit(x+dx*(ny-y)/dy, w)
			if j, a, b := cross(tiles, i, true, dy > 0, clamp, along); j >= 0 {
				return j, a, b
			}
		} else if !vertical && hitX {
			along := limit(y+dy*(nx-x)/dx, h)
			if j, a, b := cross(tiles, i, false, dx > 0, clamp, along); j >= 0 {
				return j, a, b
			}
		}
		vertical = !vertical
	}
	return -1, 0, 0
}

// A one-pixel input must still move on a magnified display. Avoid converting
// the current point to virtual coordinates for every move, which causes
// accumulated rounding drift or a stuck pointer on downscaled displays.
func motion(delta, scale int) int {
	if scale <= 0 || scale == 100 || delta == 0 {
		return delta
	}
	magnitude := max(1, (abs(delta)*100+scale/2)/scale)
	if delta < 0 {
		return -magnitude
	}
	return magnitude
}

// Step advances an already remote cursor. One event traverses at most one
// boundary and lands on the entry edge. Stationary or tangential moves never
// send it back. A missing source returns an empty ID to request a local reset.
func Step(tiles []Tile, deviceID string, x, y, dx, dy int, clamp bool) (string, int, int) {
	return step(tiles, deviceID, x, y, dx, dy, clamp, true)
}

// StepWithin keeps a pressed button or modifier on one receiver while still
// allowing ordinary movement between its native displays.
func StepWithin(tiles []Tile, deviceID string, x, y, dx, dy int, clamp bool) (string, int, int) {
	return step(tiles, deviceID, x, y, dx, dy, clamp, false)
}

func step(tiles []Tile, deviceID string, x, y, dx, dy int, clamp, handoff bool) (string, int, int) {
	i := containing(tiles, deviceID, x, y)
	if i < 0 {
		return "", 0, 0
	}
	t := tiles[i]
	x, y = t.oriented(x, y)
	w, h := t.orientedSize()
	dx, dy = motion(dx, t.Scale), motion(dy, t.Scale)
	if j, a, b := boundary(tiles, i, x, y, dx, dy, w, h, clamp); j >= 0 {
		if tiles[j].Device == deviceID {
			// The receiver consumes absolute coordinates. Preserve the
			// entire physical delta across a seam, even during a drag.
			nx, ny := t.native(x+dx, y+dy)
			if containing(tiles, deviceID, nx, ny) >= 0 {
				return deviceID, nx, ny
			}
			// Overshot the far side or a corner of a shorter screen.
			s := tiles[j].Screen
			return deviceID, s.X + limit(nx-s.X, s.W), s.Y + limit(ny-s.Y, s.H)
		}
		if handoff {
			return tiles[j].Device, a, b
		}
	}
	x, y = t.native(limit(x+dx, w), limit(y+dy, h))
	return deviceID, x, y
}
