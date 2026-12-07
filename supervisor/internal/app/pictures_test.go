package app

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"net/http"
	"testing"

	"github.com/a2aproject/a2a-go/v2/a2a"

	v1 "aviary/api/v1"
	"aviary/supervisor/internal/driver"
)

// pictureOf returns a PNG picture of the size in base64.
func pictureOf(t *testing.T, width, height int) string {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, width, height))
	for x := range width {
		for y := range height {
			img.Set(x, y, color.NRGBA{R: uint8(x), G: uint8(y), B: 200, A: 255})
		}
	}
	var out bytes.Buffer
	if err := png.Encode(&out, img); err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(out.Bytes())
}

// picturesOf returns the image blocks of the content of the turn's tool
// call t1.
func picturesOf(turn v1.Turn) []map[string]any {
	for _, item := range turn.Items {
		var call struct {
			Type, ID string
			Content  []map[string]any
		}
		if json.Unmarshal(item, &call) == nil && call.Type == "tool_call" && call.ID == "t1" {
			return call.Content
		}
	}
	return nil
}

// The preview of an ended turn has a thumbnail in place of each picture
// that a tool showed, also of one that the runner moved out of its event,
// and the turn read whole has the pictures.
func TestThumbnailsOfPictures(t *testing.T) {
	t.Parallel()
	s := install(t, func(config *driver.Config) { config.PreviewBytes = 16 }).supervisor()
	sent := tell(t, s.remote(s.agent(), a2a.TransportProtocolHTTPJSON), saying("", "show the charts"))
	given := s.service.TurnWith(t, string(sent.ID))
	shown, moved := pictureOf(t, 300, 150), pictureOf(t, 150, 300)
	given.Keep("1", moved)
	given.Tell("started", started)
	given.Tell("tool.call", map[string]any{"id": "t1", "title": "draw", "status": "completed", "content": []any{
		map[string]any{"type": "image", "data": shown, "mimeType": "image/png"},
		map[string]any{"type": "image", "mimeType": "image/png", "data": map[string]any{"aviary_value": "1", "size": len(moved), "head": moved[:40]}},
	}})
	given.Tell("finished", finished)
	eventually(t, "the turn is recorded", func() bool { return s.recorded(sent.ID) })

	turns := "/v1/sessions/" + sent.ContextID + "/turns"
	var listed v1.Turns
	if status := s.request("GET", turns, "", &listed); status != http.StatusOK || len(listed.Turns) != 1 {
		t.Fatalf("GET the turns: %d, %+v", status, listed)
	}
	thumbnails := picturesOf(listed.Turns[0])
	if len(thumbnails) != 2 {
		t.Fatalf("the preview's pictures = %v", thumbnails)
	}
	for i, want := range []image.Point{image.Pt(128, 64), image.Pt(64, 128)} {
		block := thumbnails[i]
		data, _ := block["data"].(string)
		raw, _ := base64.StdEncoding.DecodeString(data)
		config, err := jpeg.DecodeConfig(bytes.NewReader(raw))
		if block["thumbnail"] != true || block["mimeType"] != "image/jpeg" || err != nil || image.Pt(config.Width, config.Height) != want {
			t.Errorf("picture %d of the preview = %v, %v %v; want a %v JPEG thumbnail", i, block["mimeType"], config, err, want)
		}
	}

	var whole v1.Turn
	if status := s.request("GET", turns+"/"+string(sent.ID), "", &whole); status != http.StatusOK {
		t.Fatalf("GET the turn: %d", status)
	}
	pictures := picturesOf(whole)
	if len(pictures) != 2 || pictures[0]["data"] != shown || pictures[1]["data"] != moved ||
		pictures[0]["thumbnail"] != nil || pictures[0]["mimeType"] != "image/png" {
		t.Errorf("the turn whole has pictures %.200v, want the pictures", pictures)
	}
}
