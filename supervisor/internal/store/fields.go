package store

import (
	"bytes"
	"crypto/sha256"
	"encoding"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"hash"

	"aviary/supervisor/internal/store/internal/db"
	"aviary/supervisor/internal/turnrecord"
)

const (
	segmentBytes = 64 << 10
	previewBytes = 4 << 10
)

type fieldVersion struct {
	Head       []byte `json:"head,omitempty"`
	Generation int64  `json:"generation"`
	Format     string `json:"format"`
	End        int64  `json:"end"`
	Digest     []byte `json:"digest"`
	Size       int64  `json:"size"` // Upper bound for the encoded field on a history page.
}

// Only the last message can grow. The hash state belongs to the in-memory
// checkpoint, never to the database. Restore rebuilds it from verified bytes.
type prefix struct {
	kind, messageID string
	body, media     fieldHash
}

type fieldHash struct {
	format, state, head string
	end, size           int64
}

// Keep small values intact. Only plain text has a useful prefix when
// the value is too large to show inline.
func previewLength(format string, end int64) int64 {
	if end <= previewBytes {
		return end
	}
	if format == turnrecord.UTF8 {
		return 1024
	}
	return 0
}

func (f *fieldHash) extend(field turnrecord.Field, generation int64, resumable bool) (fieldVersion, error) {
	h := sha256.New()
	if f.state != "" {
		if f.format != field.Format {
			return fieldVersion{}, turnrecord.ErrConflict
		}
		if err := h.(encoding.BinaryUnmarshaler).UnmarshalBinary([]byte(f.state)); err != nil {
			return fieldVersion{}, err
		}
	}
	h.Write(field.Data)
	f.format = field.Format
	f.end += int64(len(field.Data))
	n := previewLength(f.format, f.end)
	if n <= int64(len(f.head)) {
		f.head = f.head[:n]
	} else {
		f.head += string(field.Data[:n-int64(len(f.head))])
	}
	f.size += encodedSize(field)
	if resumable {
		f.state = hashState(h)
	}
	return fieldVersion{
		Generation: generation, Format: field.Format, End: f.end, Digest: h.Sum(nil), Size: f.size,
		Head: []byte(f.head),
	}, nil
}

func hashState(h hash.Hash) string {
	state, _ := h.(encoding.BinaryMarshaler).MarshalBinary()
	return string(state)
}

func encodedSize(field turnrecord.Field) int64 {
	n := int64(len(field.Data))
	switch field.Format {
	case turnrecord.Blocks:
		// Each media block is quoted and padded separately on the wire.
		return n + 4*int64(bytes.Count(field.Data, []byte{'\n'}))
	case turnrecord.Binary:
		return 4 * ((n + 2) / 3)
	case turnrecord.UTF8:
		// Match encoding/json's escaping without building another string.
		for i, b := range field.Data {
			switch b {
			case '"', '\\', '\b', '\f', '\n', '\r', '\t':
				n++
			case '<', '>', '&':
				n += 5
			case 0xe2:
				if i+2 < len(field.Data) && field.Data[i+1] == 0x80 && (field.Data[i+2] == 0xa8 || field.Data[i+2] == 0xa9) {
					n += 3
				}
			default:
				if b < 0x20 {
					n += 5
				}
			}
		}
	}
	return n
}

// Bind individual reads to the field and position as well as its bytes.
// The turn ID is deliberately absent so a fork can copy segments verbatim.
func segmentDigest(seq int, name string, version fieldVersion, at int64, body []byte) []byte {
	h := sha256.New()
	var pos [24]byte
	binary.BigEndian.PutUint64(pos[:8], uint64(seq))
	binary.BigEndian.PutUint64(pos[8:16], uint64(version.Generation))
	binary.BigEndian.PutUint64(pos[16:], uint64(at))
	h.Write(pos[:])
	h.Write([]byte(name))
	h.Write([]byte{0})
	h.Write([]byte(version.Format))
	h.Write([]byte{0})
	h.Write(body)
	return h.Sum(nil)
}

func (v fieldVersion) validSegment(seq int, name string, at int64, body, digest []byte) bool {
	return v.Generation > 0 && at >= 0 && at <= v.End-int64(len(body)) && len(body) > 0 && len(body) <= segmentBytes &&
		bytes.Equal(segmentDigest(seq, name, v, at, body), digest)
}

func (c *TurnCheckpoint) addItem(items *db.UpsertTurnItemsParams, change turnrecord.Change) error {
	kind, err := change.Validate()
	if err != nil {
		return err
	}
	seq := int32(change.Seq)
	// A replacement takes the revision being committed. A message can
	// only grow, so its earlier references remain valid at generation 1.
	generation := c.revision + 1
	var next prefix
	if kind != "" {
		generation = 1
		if change.Seq <= c.count {
			next = c.prefix
			if change.Seq != c.count || next.kind != kind || next.messageID != change.MessageID ||
				change.Offset == 0 || change.Offset != next.body.end {
				return turnrecord.ErrConflict
			}
		} else if change.Offset != 0 {
			return turnrecord.ErrConflict
		}
		next.kind, next.messageID = kind, change.MessageID
	} else if change.Seq == c.count && c.prefix.kind != "" {
		return turnrecord.ErrConflict
	}
	if change.Partial {
		items.Patches = append(items.Patches, seq)
	}
	versions := make(map[string]fieldVersion, len(change.Fields))
	for name, field := range change.Fields {
		var scratch fieldHash
		sum := &scratch
		if kind != "" {
			sum = &next.body
			if name == "content.data" {
				sum = &next.media
			}
		}
		if sum.state == "" {
			// JSON member separator, quoted key and colon, plus value delimiters.
			sum.size = int64(len(name) + 4)
			if field.Format == turnrecord.UTF8 || field.Format == turnrecord.Blocks {
				sum.size += 2
			}
		}
		at := sum.end
		version, err := sum.extend(field, generation, kind != "")
		if err != nil {
			return err
		}
		versions[name] = version
		for start := 0; start < len(field.Data); start += segmentBytes {
			body := field.Data[start:min(start+segmentBytes, len(field.Data))]
			items.Owners = append(items.Owners, seq)
			items.Names = append(items.Names, name)
			items.Generations = append(items.Generations, generation)
			items.Offsets = append(items.Offsets, at)
			items.Bodies = append(items.Bodies, body)
			items.Digests = append(items.Digests, segmentDigest(change.Seq, name, version, at, body))
			at += int64(len(body))
		}
	}
	if next.media.end > 0 && versions["content.data"].End == 0 {
		// A block with no media keeps the already committed binary prefix.
		v, err := next.media.extend(turnrecord.Field{Format: turnrecord.Binary}, generation, true)
		if err != nil {
			return err
		}
		versions["content.data"] = v
	}
	manifest, err := json.Marshal(versions)
	if err != nil {
		return fmt.Errorf("turn fields: %w", err)
	}
	items.Seqs = append(items.Seqs, seq)
	items.Items = append(items.Items, change.Header)
	items.MessageIds = append(items.MessageIds, change.MessageID)
	items.Manifests = append(items.Manifests, manifest)
	if change.Seq >= c.count {
		c.count, c.prefix = change.Seq, next
	}
	return nil
}
