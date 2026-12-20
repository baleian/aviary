package v1

// Source pins one field of a turn item to a committed prefix. Item
// counts from one, including items omitted from the A2A history.
// Appending advances End, replacing a value changes Generation.
type Source struct {
	TurnID     string `json:"turn_id"`
	Item       int    `json:"item"`
	Field      string `json:"field"`
	Generation int64  `json:"generation"`
	End        int64  `json:"end"`
}

// CanRead reports whether available holds this entire version and the
// requested byte range [start, end) is within its pinned prefix.
func (s Source) CanRead(available Source, start, end int64) bool {
	return s.TurnID != "" && s.Item > 0 && s.Field != "" && s.Generation > 0 &&
		s.TurnID == available.TurnID && s.Item == available.Item && s.Field == available.Field &&
		s.Generation == available.Generation && s.End <= available.End &&
		start >= 0 && start <= end && end <= s.End
}
