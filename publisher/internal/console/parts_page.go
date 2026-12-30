package console

// Parts shows each component in every state. Only the gallery has it.
type Parts struct {
	Frame
	Say    []Say // the first is the heading
	Also   []Also
	Tiles  []Tile
	Meters []Meter
	Words  Words
	When   Time
}

func (*Parts) template() string { return "parts" }
