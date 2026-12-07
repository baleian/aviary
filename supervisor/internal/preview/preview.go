// Package preview cuts the texts in what a turn said and did, as the
// database keeps a preview of it.
package preview

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"unicode/utf8"
)

// held names the fields of a turn's items and messages whose strings hold
// what was said and done. Other fields, such as types, IDs, statuses and the
// bytes of files, are never cut.
var held = map[string]bool{"text": true, "input": true, "output": true, "content": true, "meta": true, "data": true}

// Cut returns the JSON value with each string in a field that held names,
// at any depth, cut to its first longest bytes if it is longer, at a
// character's boundary, and followed by how many bytes were cut, as in
// "abc... [12 more bytes cut]". It reports whether it cut a string.
// Everything else stays as it was, in the same order. A longest of 0 or less
// cuts nothing.
func Cut(value json.RawMessage, longest int) (json.RawMessage, bool, error) {
	if longest <= 0 || len(value) == 0 {
		return value, false, nil
	}
	decoder := json.NewDecoder(bytes.NewReader(value))
	decoder.UseNumber()
	c := cutter{decoder: decoder, longest: longest}
	if err := c.value(false); err != nil {
		return nil, false, fmt.Errorf("cut the texts of a value: %w", err)
	}
	return c.out.Bytes(), c.cut, nil
}

// Text returns the text cut to its first longest bytes, at a character's
// boundary, and followed by how many bytes were cut, and whether it cut it.
func Text(text string, longest int) (string, bool) {
	if longest <= 0 || len(text) <= longest {
		return text, false
	}
	end := longest
	for end > 0 && !utf8.RuneStart(text[end]) {
		end--
	}
	return text[:end] + "... [" + strconv.Itoa(len(text)-end) + " more bytes cut]", true
}

type cutter struct {
	decoder *json.Decoder
	longest int
	out     bytes.Buffer
	cut     bool
}

// value copies the next value of the decoder to out, with its strings cut
// if it is held, in a field that held names.
func (c *cutter) value(isHeld bool) error {
	token, err := c.decoder.Token()
	if err != nil {
		return err
	}
	switch token := token.(type) {
	case json.Delim:
		closing := byte('}')
		if token == '[' {
			closing = ']'
		}
		c.out.WriteByte(byte(token))
		for first := true; c.decoder.More(); first = false {
			if !first {
				c.out.WriteByte(',')
			}
			inside := isHeld
			if token == '{' {
				key, err := c.decoder.Token()
				if err != nil {
					return err
				}
				c.text(key.(string))
				c.out.WriteByte(':')
				inside = isHeld || held[key.(string)]
			}
			if err := c.value(inside); err != nil {
				return err
			}
		}
		if _, err := c.decoder.Token(); err != nil {
			return err
		}
		c.out.WriteByte(closing)
	case string:
		if !isHeld {
			c.text(token)
			break
		}
		text, cut := Text(token, c.longest)
		c.cut = c.cut || cut
		c.text(text)
	case json.Number:
		c.out.WriteString(token.String())
	case bool:
		c.out.WriteString(strconv.FormatBool(token))
	case nil:
		c.out.WriteString("null")
	}
	return nil
}

// text writes the string as JSON, without escaping HTML.
func (c *cutter) text(text string) {
	encoder := json.NewEncoder(&c.out)
	encoder.SetEscapeHTML(false)
	// A string always encodes.
	_ = encoder.Encode(text)
	// Encode ends the value with a newline.
	c.out.Truncate(c.out.Len() - 1)
}
