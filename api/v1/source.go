package v1

import "encoding/json"

// Source pins one field of a turn item to a committed prefix. Item
// counts from one. Zero identifies the input or a failure on the turn.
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
	return s.TurnID != "" && s.Item >= 0 && (s.Item > 0 || s.End == available.End) && s.Field != "" && s.Generation > 0 &&
		s.TurnID == available.TurnID && s.Item == available.Item && s.Field == available.Field &&
		s.Generation == available.Generation && s.End <= available.End &&
		start >= 0 && start <= end && end <= s.End
}

// Excerpt identifies a field that isn't fully present in a turn page.
type Excerpt struct {
	Source
	Format  string `json:"format"`
	SHA256  string `json:"sha256,omitempty"`
	Preview string `json:"preview,omitempty"`
	Media   bool   `json:"media,omitempty"`
	NoDiff  bool   `json:"no_diff,omitempty"` // Tool content known to contain no file changes.
}

// ItemPage continues the items of a single turn at the requested revision.
type ItemPage struct {
	Surfaces        []string          `json:"surfaces,omitempty"`
	SurfaceRequests []SurfaceRequest  `json:"surface_requests,omitempty"`
	Items           []json.RawMessage `json:"items"`
	Sources         []Source          `json:"sources,omitempty"`
	Excerpts        []Excerpt         `json:"excerpts,omitempty"`
	NextItem        int               `json:"next_item,omitempty"`
	Revision        int64             `json:"revision"`
}
