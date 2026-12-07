package preview

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/draw"
	// The pictures that a thumbnail is made of.
	_ "image/gif"
	"image/jpeg"
	_ "image/png"

	xdraw "golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

const (
	// thumbnailSide is the longest side of a thumbnail, in pixels.
	thumbnailSide = 128
	// thumbnailQuality is the JPEG quality of a thumbnail.
	thumbnailQuality = 70
	// maxThumbnailBytes is the most bytes of a thumbnail in base64. A picture
	// whose thumbnail is longer is cut as a text.
	maxThumbnailBytes = 16 << 10
	// maxPicturePixels is the most pixels of a picture that a thumbnail is
	// made of: decoding a picture takes four bytes for each of its pixels.
	maxPicturePixels = 4096 * 4096
	// maxPictureBytes is the most bytes of a picture, in base64, that a
	// thumbnail is made of.
	maxPictureBytes = 32 << 20
)

// thumbnailBlock is an ACP image block of a turn's preview that stands for
// a picture: a small JPEG of it.
type thumbnailBlock struct {
	Type      string `json:"type"`
	MimeType  string `json:"mimeType"`
	Data      string `json:"data"`
	Thumbnail bool   `json:"thumbnail"`
}

// Thumbnail returns a JPEG of the picture, both in base64, that is at most
// thumbnailSide pixels on its longest side, and false if the picture is not
// a PNG, JPEG, GIF or WebP picture, or has more than maxPicturePixels pixels.
// Transparent parts are white.
func Thumbnail(picture string) (string, bool) {
	if len(picture) > maxPictureBytes {
		return "", false
	}
	raw, err := base64.StdEncoding.DecodeString(picture)
	if err != nil {
		return "", false
	}
	config, _, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil || config.Width <= 0 || config.Height <= 0 || config.Width*config.Height > maxPicturePixels {
		return "", false
	}
	src, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return "", false
	}
	width, height := config.Width, config.Height
	if longest := max(width, height); longest > thumbnailSide {
		width = max(1, width*thumbnailSide/longest)
		height = max(1, height*thumbnailSide/longest)
	}
	dst := image.NewRGBA(image.Rect(0, 0, width, height))
	draw.Draw(dst, dst.Bounds(), image.White, image.Point{}, draw.Src)
	xdraw.CatmullRom.Scale(dst, dst.Bounds(), src, src.Bounds(), xdraw.Over, nil)
	var out bytes.Buffer
	if err := jpeg.Encode(&out, dst, &jpeg.Options{Quality: thumbnailQuality}); err != nil {
		return "", false
	}
	small := base64.StdEncoding.EncodeToString(out.Bytes())
	if len(small) > maxThumbnailBytes {
		return "", false
	}
	return small, true
}
