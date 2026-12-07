package preview_test

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"strings"
	"testing"

	"aviary/supervisor/internal/preview"
)

// picture returns a PNG picture in base64, of the size, whose left half is
// transparent and whose right half is red.
func picture(t *testing.T, width, height int) string {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, width, height))
	for x := width / 2; x < width; x++ {
		for y := range height {
			img.Set(x, y, color.NRGBA{R: 255, A: 255})
		}
	}
	var out bytes.Buffer
	if err := png.Encode(&out, img); err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(out.Bytes())
}

// jpegOf returns the JPEG picture that is the thumbnail in base64.
func jpegOf(t *testing.T, thumbnail string) image.Image {
	t.Helper()
	raw, err := base64.StdEncoding.DecodeString(thumbnail)
	if err != nil {
		t.Fatal(err)
	}
	img, err := jpeg.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("the thumbnail is not a JPEG picture: %v", err)
	}
	return img
}

// A thumbnail is a JPEG picture no larger than 128 pixels on its longest
// side, of the same shape, with its transparent parts white.
func TestThumbnail(t *testing.T) {
	t.Parallel()
	small, made := preview.Thumbnail(picture(t, 400, 200))
	if !made {
		t.Fatal("no thumbnail of a PNG picture")
	}
	img := jpegOf(t, small)
	if size := img.Bounds().Size(); size != image.Pt(128, 64) {
		t.Errorf("the thumbnail is %v, want 128x64", size)
	}
	if r, g, b, _ := img.At(10, 32).RGBA(); r>>8 < 240 || g>>8 < 240 || b>>8 < 240 {
		t.Errorf("the transparent part is %d %d %d, want white", r>>8, g>>8, b>>8)
	}
	if r, g, b, _ := img.At(118, 32).RGBA(); r>>8 < 200 || g>>8 > 60 || b>>8 > 60 {
		t.Errorf("the red part is %d %d %d, want red", r>>8, g>>8, b>>8)
	}
	// A small picture is not made larger.
	if small, made := preview.Thumbnail(picture(t, 40, 20)); !made || jpegOf(t, small).Bounds().Size() != image.Pt(40, 20) {
		t.Errorf("the thumbnail of a 40x20 picture = %v", made)
	}
	// A picture with too many pixels, or what is not a picture, has none.
	large := image.NewGray(image.Rect(0, 0, 4097, 4096))
	var out bytes.Buffer
	if err := png.Encode(&out, large); err != nil {
		t.Fatal(err)
	}
	for name, given := range map[string]string{
		"too many pixels": base64.StdEncoding.EncodeToString(out.Bytes()),
		"not a picture":   base64.StdEncoding.EncodeToString([]byte("hello")),
		"not base64":      "!!!",
	} {
		if _, made := preview.Thumbnail(given); made {
			t.Errorf("a thumbnail of what has %s", name)
		}
	}
}

// A preview has a thumbnail in place of each picture of an image block that
// is longer than its texts, made of the whole picture.
func TestPreview(t *testing.T) {
	t.Parallel()
	whole := picture(t, 400, 200)
	block := func(data any) string {
		encoded, _ := json.Marshal(map[string]any{"type": "image", "data": data, "mimeType": "image/png"})
		return string(encoded)
	}
	moved := map[string]any{"aviary_value": "1", "size": len(whole), "head": whole[:10]}
	fetch := func(found bool) func(string) (string, bool, error) {
		return func(reference string) (string, bool, error) {
			if reference != "1" {
				t.Errorf("fetch of %q", reference)
			}
			return whole, found, nil
		}
	}
	thumbnailOf := func(value json.RawMessage) string {
		var item struct {
			Content []struct {
				Type, MimeType, Data string
				Thumbnail            bool
			}
		}
		if json.Unmarshal(value, &item) != nil || len(item.Content) != 1 || !item.Content[0].Thumbnail ||
			item.Content[0].Type != "image" || item.Content[0].MimeType != "image/jpeg" {
			t.Errorf("the preview %s has no thumbnail", value)
			return ""
		}
		return item.Content[0].Data
	}
	for name, data := range map[string]any{"a picture": whole, "a moved picture": moved} {
		item := json.RawMessage(`{"type":"tool_call","output":"0123456789abcdefghij","content":[` + block(data) + `]}`)
		got, cut, err := preview.Preview(item, 16, fetch(true), preview.Thumbnail)
		if err != nil || !cut || !strings.Contains(string(got), `"output":"0123456789abcdef... [4 more bytes cut]"`) {
			t.Errorf("the preview of %s = %s, %v, %v", name, got, cut, err)
		}
		if small := thumbnailOf(got); small != "" && jpegOf(t, small).Bounds().Size() != image.Pt(128, 64) {
			t.Errorf("the thumbnail of %s is not 128x64", name)
		}
	}

	// A picture that has no thumbnail is cut as a text, and one that is no
	// longer than the texts stays whole.
	none := func(string) (string, bool) { return "", false }
	for _, test := range []struct {
		name      string
		data      any
		longest   int
		found     bool
		thumbnail func(string) (string, bool)
		want      string
	}{
		{"a picture of which no thumbnail is made", whole, 16, true, none, block(whole[:16] + "... [" + itoa(len(whole)-16) + " more bytes cut]")},
		{"a moved picture that is lost", moved, 16, false, preview.Thumbnail, block(whole[:10] + "... [" + itoa(len(whole)-10) + " more bytes cut]")},
		{"a picture as long as the texts", whole, len(whole), true, none, block(whole)},
	} {
		got, _, err := preview.Preview(json.RawMessage(block(test.data)), test.longest, fetch(test.found), test.thumbnail)
		if err != nil || string(got) != test.want {
			t.Errorf("the preview of %s = %s, %v; want %s", test.name, got, err, test.want)
		}
	}
}

func itoa(n int) string {
	encoded, _ := json.Marshal(n)
	return string(encoded)
}
