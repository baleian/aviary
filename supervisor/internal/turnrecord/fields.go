package turnrecord

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Change carries one item header and the fields written by this checkpoint.
type Change struct {
	Seq       int
	MessageID string
	Header    json.RawMessage
	Fields    map[string]Field
	Offset    int64 // Committed bytes before this text or block suffix.
	Partial   bool  // Omitted fields keep their version.
}

type Field struct {
	Format string
	Data   []byte
}

const (
	UTF8   = "utf8"
	JSON   = "json"
	Blocks = "blocks"
	Binary = "binary"
)

// blockData is the field beside content that has the bytes of its pictures.
const blockData = "content.data"

// Stored tells what the database has in a field, by which a writer knows the
// value when it comes again.
type Stored struct {
	Format string
	End    int64
	Digest [sha256.Size]byte
}

func (s Stored) is(f Field) bool {
	return s.Format == f.Format && s.End == int64(len(f.Data)) && s.Digest == sha256.Sum256(f.Data)
}

// BlockHints describes a tool result without reading its body again.
func (f Field) BlockHints() (noDiff, media bool, preview string) {
	if f.Format != Blocks {
		return false, false, ""
	}
	noDiff = true
	for line := range bytes.Lines(f.Data) {
		var block struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if jsonv2.Unmarshal(line, &block) != nil || block.Type == "" {
			noDiff = false
			continue
		}
		switch block.Type {
		case "diff":
			noDiff = false
		case "resource", "image", "audio":
			media = true
		case "text":
			if preview == "" {
				head := block.Text[:min(1024, len(block.Text))]
				for len(head) > 0 && !utf8.ValidString(head) {
					head = head[:len(head)-1]
				}
				preview = strings.Clone(head)
			}
		}
	}
	if media {
		preview = ""
	}
	return noDiff, media, preview
}

// Validate checks the body shape and returns the kind of appendable item.
// The store checks its identity and byte offset against the writer's prefix.
func (c Change) Validate() (string, error) {
	var header struct{ Type string }
	if json.Unmarshal(c.Header, &header) != nil {
		return "", ErrConflict
	}
	var message string
	switch header.Type {
	case itemMessage, itemThought:
		message = header.Type
		if !messageFields(c.Fields) || c.Partial {
			return "", ErrConflict
		}
	case itemToolCall, itemApproval, itemSurface:
	case itemPlan, itemMcpUnsupported, itemSubagent, itemAnswer:
		if c.Partial {
			return "", ErrConflict
		}
	default:
		return "", ErrConflict
	}
	if message == "" && (c.MessageID != "" || c.Offset != 0) {
		return "", ErrConflict
	}
	for name, f := range c.Fields {
		switch f.Format {
		case UTF8:
			if !utf8.Valid(f.Data) {
				return "", ErrConflict
			}
		case JSON:
			if !json.Valid(f.Data) {
				return "", ErrConflict
			}
		case Blocks:
			if name != "content" || (message == "" && header.Type != itemToolCall) || validateBlocks(f.Data, c.Fields[blockData].Data) != nil {
				return "", ErrConflict
			}
		case Binary:
			if name != blockData || c.Fields["content"].Format != Blocks || len(f.Data) == 0 {
				return "", ErrConflict
			}
		default:
			return "", ErrConflict
		}
	}
	return message, nil
}

func messageFields(fields map[string]Field) bool {
	if text, ok := fields["text"]; ok {
		return len(fields) == 1 && text.Format == UTF8 && len(text.Data) > 0
	}
	if fields["content"].Format != Blocks {
		return false
	}
	return len(fields) == 1 || len(fields) == 2 && fields[blockData].Format == Binary
}

func (r *Record) ChangedItems() ([]Change, error) {
	changes := make([]Change, 0, len(r.edits)+len(r.items)-r.saved)
	for _, seq := range slices.Sorted(maps.Keys(r.edits)) {
		changes = append(changes, Change{Seq: seq})
	}
	for _, it := range r.items[r.saved:] {
		changes = append(changes, Change{Seq: it.seq})
	}
	for i, c := range changes {
		var start int
		if c.Seq == r.saved {
			start, c.Offset = r.savedBody, r.savedEnd
		}
		it := r.items[c.Seq-1]
		change, err := it.change(start, c.Offset, c.Seq <= r.saved)
		if err != nil {
			return nil, err
		}
		changes[i] = change
	}
	return changes, nil
}

func (it *item) change(start int, offset int64, edit bool) (Change, error) {
	c := Change{Seq: it.seq, MessageID: string(it.messageID), Offset: offset, Fields: make(map[string]Field)}
	c.Partial = edit && (it.kind == itemToolCall || it.kind == itemApproval || it.kind == itemSurface)
	header := map[string]json.RawMessage{"type": json.RawMessage(`"` + it.kind + `"`)}
	if it.kind == itemMessage || it.kind == itemThought {
		if it.blocks != nil {
			c.blocks(it.blocks[start:])
			it.blockEnd = offset + int64(len(c.Fields["content"].Data))
		} else {
			c.Fields["text"] = Field{UTF8, it.text[start:]}
		}
	}
	for name, raw := range it.fields {
		switch {
		case name == "type":
		case inHeader(name):
			header[name] = raw
		case !c.Partial || it.changedFields[name]:
			if err := c.add(it.kind, name, raw); err != nil {
				return Change{}, err
			}
		}
	}
	if it.fields != nil {
		it.writing = make(map[string]Stored, len(c.Fields))
		for name, f := range c.Fields {
			it.writing[name] = Stored{f.Format, int64(len(f.Data)), sha256.Sum256(f.Data)}
		}
	}
	// The messages of a surface stay, since each write has all of them.
	if it.kind == itemSurface {
		if !c.Partial || it.changedFields["messages"] {
			messages, err := json.Marshal(it.messages)
			if err != nil {
				return Change{}, err
			}
			c.Fields["messages"] = Field{JSON, messages}
		}
		if it.asked {
			header["asked"] = json.RawMessage("true")
		}
	}
	var err error
	c.Header, err = json.Marshal(header)
	return c, err
}

// inHeader reports whether the field is written with every change of its item.
func inHeader(name string) bool {
	switch name {
	case "", "id", "status", "kind", "started_at", "ended_at", "outcome", "option_id", "surface", "request", blockData:
		return true
	}
	return strings.ContainsRune(name, 0)
}

// add adds the fields that store a value of an item.
func (c *Change) add(kind, name string, raw json.RawMessage) error {
	if name == "content" && kind == itemToolCall {
		var blocks []json.RawMessage
		if json.Unmarshal(raw, &blocks) == nil && len(blocks) > 0 {
			c.blocks(blocks)
			return nil
		}
	}
	field, err := value(raw)
	c.Fields[name] = field
	return err
}

func value(raw json.RawMessage) (Field, error) {
	if len(raw) > 0 && raw[0] == '"' {
		text, err := jsontext.AppendUnquote(nil, raw)
		return Field{UTF8, text}, err
	}
	data, err := json.Marshal(raw)
	return Field{JSON, data}, err
}

// A compact JSON value per line preserves block boundaries independently
// of storage chunks. Image and audio data occupy a parallel byte stream.
// Their numeric lengths in the lines delimit the corresponding raw bytes.
func (c *Change) blocks(blocks []json.RawMessage) {
	var lines, data []byte
	for _, block := range blocks {
		line, raw := splitBlock(block)
		lines = append(lines, line...)
		lines = append(lines, '\n')
		data = append(data, raw...)
	}
	c.Fields["content"] = Field{Blocks, lines}
	if len(data) > 0 {
		c.Fields[blockData] = Field{Binary, data}
	}
}

func splitBlock(block json.RawMessage) ([]byte, []byte) {
	line, _ := json.Marshal(block)
	start, end := mediaData(line)
	if end == 0 || line[start] != '"' {
		return line, nil
	}
	// Re-encoding must reproduce the runner's string. Preserve
	// noncanonical data in the block, including any embedded line breaks.
	encoded := line[start+1 : end-1]
	if bytes.IndexByte(encoded, '\\') >= 0 {
		var err error
		encoded, err = jsontext.AppendUnquote(nil, line[start:end])
		if err != nil || bytes.IndexAny(encoded, "\r\n") >= 0 {
			return line, nil
		}
	}
	raw, err := base64.StdEncoding.Strict().AppendDecode(nil, encoded)
	if err != nil || len(raw) == 0 {
		return line, nil
	}
	size := strconv.AppendInt(nil, int64(len(raw)), 10)
	return slices.Replace(line, start, end, size...), raw
}

func mediaData(line []byte) (int, int) {
	var block struct{ Type string }
	if json.Unmarshal(line, &block) != nil || (block.Type != "image" && block.Type != "audio") {
		return 0, 0
	}
	d := jsontext.NewDecoder(bytes.NewReader(line))
	if _, err := d.ReadToken(); err != nil {
		return 0, 0
	}
	for d.PeekKind() == '"' {
		key, err := d.ReadToken()
		if err != nil {
			return 0, 0
		}
		isData := key.String() == "data"
		v, err := d.ReadValue()
		if err != nil {
			return 0, 0
		}
		if isData {
			end := int(d.InputOffset())
			return end - len(v), end
		}
	}
	return 0, 0
}

func validateBlocks(lines, raw []byte) error {
	_, err := decodeBlocks(lines, raw, false)
	return err
}

func decodeBlocks(lines, raw []byte, render bool) ([]json.RawMessage, error) {
	if len(lines) == 0 {
		return nil, ErrConflict
	}
	var blocks []json.RawMessage
	for len(lines) > 0 {
		line, next, ok := bytes.Cut(lines, []byte{'\n'})
		if !ok || !json.Valid(line) {
			return nil, ErrConflict
		}
		lines = next
		start, end := mediaData(line)
		if end > 0 && line[start] >= '0' && line[start] <= '9' {
			n, err := strconv.Atoi(string(line[start:end]))
			if err != nil || n <= 0 || n > len(raw) {
				return nil, ErrConflict
			}
			if render {
				b := append(line[:start:start], '"')
				b = base64.StdEncoding.AppendEncode(b, raw[:n])
				line = append(append(b, '"'), line[end:]...)
			}
			raw = raw[n:]
		}
		if render {
			blocks = append(blocks, line)
		}
	}
	if len(raw) != 0 {
		return nil, ErrConflict
	}
	return blocks, nil
}

// Assemble returns the public item after the reader has verified all fields.
func Assemble(seq int, messageID string, header []byte, fields map[string]Field) (Item, error) {
	it, err := decodeItem(seq, messageID, header, fields)
	if err != nil {
		return Item{}, err
	}
	body, err := it.encode()
	return Item{Seq: seq, MessageID: messageID, Item: body}, err
}

func decodeItem(seq int, messageID string, header []byte, fields map[string]Field) (*item, error) {
	var values map[string]json.RawMessage
	var kind string
	if json.Unmarshal(header, &values) != nil || json.Unmarshal(values["type"], &kind) != nil {
		return nil, ErrConflict
	}
	delete(values, "type")
	it := &item{seq: seq, kind: kind}
	if err := it.identify(messageID); err != nil {
		return nil, err
	}
	if media, ok := fields[blockData]; ok && (media.Format != Binary || fields["content"].Format != Blocks) {
		return nil, ErrConflict
	}
	if kind == itemMessage || kind == itemThought {
		if len(values) != 0 || !messageFields(fields) {
			return nil, ErrConflict
		}
		if text, ok := fields["text"]; ok {
			it.text = text.Data
			return it, nil
		}
		content := fields["content"]
		var err error
		it.blocks, err = decodeBlocks(content.Data, fields[blockData].Data, true)
		it.blockEnd = int64(len(content.Data))
		return it, err
	}
	for name, field := range fields {
		if _, exists := values[name]; exists {
			return nil, ErrConflict
		}
		var err error
		switch field.Format {
		case Blocks:
			if name != "content" || kind != itemToolCall {
				return nil, ErrConflict
			}
			blocks, e := decodeBlocks(field.Data, fields[blockData].Data, true)
			if e != nil {
				return nil, e
			}
			values[name], err = json.Marshal(blocks)
		case Binary:
			if name != blockData {
				return nil, ErrConflict
			}
		case UTF8:
			values[name], err = json.Marshal(string(field.Data))
		case JSON:
			if !json.Valid(field.Data) {
				return nil, ErrConflict
			}
			values[name] = field.Data
		default:
			return nil, ErrConflict
		}
		if err != nil {
			return nil, err
		}
	}
	it.fields = values
	if kind == itemSurface {
		if err := it.restoreSurface(); err != nil {
			return nil, err
		}
	}
	return it, nil
}

// Change splits a complete item into its initial fields.
func (i Item) Change() (Change, error) {
	r := New()
	if err := r.restoreItem(i); err != nil {
		return Change{}, err
	}
	r.items[0].seq = i.Seq
	return r.items[0].change(0, 0, false)
}
