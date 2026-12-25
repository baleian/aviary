package turnrecord

import (
	"encoding/base64"
	"encoding/json"
	"path"
)

// Media is a file that a content block holds: an image, audio or an embedded
// resource.
type Media struct {
	Name, Type string
	Data       []byte
}

// MediaOf returns the file that the block holds, if it holds one.
func MediaOf(block json.RawMessage) (Media, bool) {
	var sent struct {
		Type     string `json:"type"`
		Data     string `json:"data"`
		MimeType string `json:"mimeType"`
		Resource *struct {
			URI      string  `json:"uri"`
			MimeType string  `json:"mimeType"`
			Text     *string `json:"text"`
			Blob     *string `json:"blob"`
		} `json:"resource"`
	}
	// The block comes from the sandbox, and need not read as an ACP block.
	_ = json.Unmarshal(block, &sent)
	switch {
	case (sent.Type == "image" || sent.Type == "audio") && sent.Data != "":
		data, err := base64.StdEncoding.DecodeString(sent.Data)
		return Media{Type: sent.MimeType, Data: data}, err == nil
	case sent.Type == "resource" && sent.Resource != nil && sent.Resource.Text != nil:
		return Media{Name: path.Base(sent.Resource.URI), Type: sent.Resource.MimeType, Data: []byte(*sent.Resource.Text)}, true
	case sent.Type == "resource" && sent.Resource != nil && sent.Resource.Blob != nil:
		data, err := base64.StdEncoding.DecodeString(*sent.Resource.Blob)
		return Media{Name: path.Base(sent.Resource.URI), Type: sent.Resource.MimeType, Data: data}, err == nil
	}
	return Media{}, false
}
