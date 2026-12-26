package tools

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"image"
	_ "image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"math"

	_ "golang.org/x/image/bmp"
	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"

	"github.com/tokove/gi/agent-core"
	"github.com/tokove/gi/ai"
)

const (
	imageEdge    = 2000
	imagePayload = 9 << 19 // 4.5 MiB after base64 encoding
	// Bound both compressed input and decoded pixels before allocating a raster.
	imageInputBytes = 64 << 20
	imagePixels     = 40_000_000
)

func readImage(ctx context.Context, r io.Reader, mime string) (agent.ToolResult, error) {
	data, err := io.ReadAll(io.LimitReader(r, imageInputBytes+1))
	if err != nil {
		return agent.ToolResult{}, err
	}
	if err := ctx.Err(); err != nil {
		return agent.ToolResult{}, err
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	w, h := cfg.Width, cfg.Height
	if err != nil || len(data) > imageInputBytes || w <= 0 || h <= 0 || w > imagePixels/h {
		return result("Image omitted: invalid image or input exceeds the decode limit."), nil
	}
	note := ""
	if max(w, h) > imageEdge || base64.StdEncoding.EncodedLen(len(data)) >= imagePayload {
		src, _, err := image.Decode(bytes.NewReader(data))
		if err != nil {
			return result("Image omitted: cannot decode image."), nil
		}
		scale := min(1.0, float64(imageEdge)/float64(max(w, h)))
		width := max(1, int(math.Round(float64(w)*scale)))
		height := max(1, int(math.Round(float64(h)*scale)))
		for {
			if err := ctx.Err(); err != nil {
				return agent.ToolResult{}, err
			}
			dst := image.NewRGBA(image.Rect(0, 0, width, height))
			draw.CatmullRom.Scale(dst, dst.Bounds(), src, src.Bounds(), draw.Src, nil)
			data, mime = encodeImage(dst)
			if data != nil {
				note = fmt.Sprintf(" [Resized from %dx%d to %dx%d]", w, h, width, height)
				break
			}
			if width == 1 && height == 1 {
				return result("Image omitted: cannot fit image within the output limit."), nil
			}
			width, height = max(1, width*3/4), max(1, height*3/4)
		}
	}
	out := result("Read image file [" + mime + "]" + note)
	out.Content = append(out.Content, ai.ImageContent{MIMEType: mime, Data: base64.StdEncoding.EncodeToString(data)})
	return out, ctx.Err()
}

func encodeImage(img image.Image) ([]byte, string) {
	var lossless, photo bytes.Buffer
	pngErr := png.Encode(&lossless, img)
	for _, q := range []int{80, 85, 70, 55, 40} {
		photo.Reset()
		jpegErr := jpeg.Encode(&photo, img, &jpeg.Options{Quality: q})
		if pngErr == nil && (jpegErr != nil || lossless.Len() <= photo.Len()) && base64.StdEncoding.EncodedLen(lossless.Len()) < imagePayload {
			return lossless.Bytes(), "image/png"
		}
		if jpegErr == nil && base64.StdEncoding.EncodedLen(photo.Len()) < imagePayload {
			return photo.Bytes(), "image/jpeg"
		}
	}
	return nil, ""
}
