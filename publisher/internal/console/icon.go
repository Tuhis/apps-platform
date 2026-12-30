package console

import "strconv"

// An app's icon is drawn from its name (D2). The hash, the colours and the
// order of everything here must stay, or every app gets another icon.

type icon struct {
	Ground string
	Shapes []shape
}

type shape struct{ Transform, Path, Fill string }

// iconColors are the ground, and the first and second colour of the shapes.
var iconColors = [12][3]string{
	{"#ffd23f", "#1f3b73", "#f25c54"}, {"#bfe3d0", "#0b5d4e", "#f4a63a"}, {"#ffc7b8", "#8c1c3a", "#ff7a59"},
	{"#1d4ed8", "#bcd4ff", "#ffd23f"}, {"#f25c54", "#ffe3cf", "#3d1a3f"}, {"#d9ccff", "#43269c", "#ff8552"},
	{"#0f766e", "#c9f2df", "#ffcf56"}, {"#ffe08a", "#9a3b12", "#2b7a4b"}, {"#1c1c3a", "#ff9ec4", "#ffd23f"},
	{"#ff9f43", "#5b1a2e", "#fff0d6"}, {"#9ad7f5", "#12355b", "#ff6b4a"}, {"#e8475f", "#ffd9a0", "#2d1b4e"},
}

const (
	quarter  = "M0 0H50A50 50 0 0 1 0 50Z"
	circle   = "M25 5A20 20 0 1 1 24.9 5Z"
	triangle = "M0 0H50L0 50Z"
	half     = "M0 0H50A25 25 0 0 1 0 0Z"
)

type cell struct {
	path string
	turn uint32 // quarters, added to the icon's own
}

var iconLayouts = [7][4]cell{
	{{quarter, 0}, {quarter, 1}, {quarter, 2}, {quarter, 3}},
	{{quarter, 0}, {quarter, 2}, {quarter, 2}, {quarter, 0}},
	{{triangle, 0}, {triangle, 2}, {triangle, 2}, {triangle, 0}},
	{{quarter, 0}, {circle, 0}, {circle, 0}, {quarter, 2}},
	{{quarter, 0}, {quarter, 1}, {circle, 0}, {quarter, 1}},
	{{half, 0}, {half, 1}, {half, 3}, {half, 2}},
	{{quarter, 0}, {triangle, 1}, {circle, 0}, {quarter, 3}},
}

// iconHash is FNV-1a with murmur's last steps, so that names which differ in
// one letter look different.
func iconHash(name string) uint32 {
	x := uint32(2166136261)
	for i := range len(name) {
		x ^= uint32(name[i])
		x *= 16777619
	}
	x ^= x >> 15
	x *= 2246822507
	x ^= x >> 13
	x *= 3266489909
	return x ^ x>>16
}

func newIcon(name string) icon {
	x := iconHash(name)
	colors := iconColors[x%12]
	layout := iconLayouts[(x>>8)%7]
	turn, accent, both := (x>>14)%4, int((x>>17)%4), (x>>19)%2 == 1
	i := icon{Ground: colors[0]}
	for n, c := range layout {
		fill := colors[1]
		if c.path == circle || n == accent || both && n == 3-accent {
			fill = colors[2]
		}
		angle := 0
		if c.path != circle {
			angle = int((turn+c.turn)%4) * 90
		}
		i.Shapes = append(i.Shapes, shape{
			Transform: "translate(" + strconv.Itoa(n%2*50) + " " + strconv.Itoa(n/2*50) + ") rotate(" + strconv.Itoa(angle) + " 25 25)",
			Path:      c.path, Fill: fill,
		})
	}
	return i
}
