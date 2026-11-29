package utils

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"

	"golang.org/x/image/webp"
)

func readUint24LE(b []byte) int {
	return int(b[0]) | int(b[1])<<8 | int(b[2])<<16
}

// wrapWebPBitstream wraps raw WebP frame sub-chunks (VP8, VP8L, or ALPH+VP8)
// inside a valid standalone RIFF/WEBP container so golang.org/x/image/webp can
// decode it directly without external tools.
func wrapWebPBitstream(payload []byte, w, h int) []byte {
	hasAlpha := false
	pos := 0
	for pos+8 <= len(payload) {
		id := string(payload[pos : pos+4])
		sz := int(binary.LittleEndian.Uint32(payload[pos+4 : pos+8]))
		if id == "ALPH" {
			hasAlpha = true
			break
		}
		pos += 8 + sz + (sz % 2)
	}

	var body bytes.Buffer
	if hasAlpha {
		vp8x := make([]byte, 18)
		copy(vp8x[0:4], "VP8X")
		binary.LittleEndian.PutUint32(vp8x[4:8], 10)
		vp8x[8] = 0x10 // Alpha flag
		wm1 := w - 1
		hm1 := h - 1
		vp8x[12], vp8x[13], vp8x[14] = byte(wm1), byte(wm1>>8), byte(wm1>>16)
		vp8x[15], vp8x[16], vp8x[17] = byte(hm1), byte(hm1>>8), byte(hm1>>16)
		body.Write(vp8x)
	}
	body.Write(payload)

	out := make([]byte, 12+body.Len())
	copy(out[0:4], "RIFF")
	binary.LittleEndian.PutUint32(out[4:8], uint32(body.Len()+4))
	copy(out[8:12], "WEBP")
	copy(out[12:], body.Bytes())
	return out
}

// DecodeWebPFrames decodes both static and animated RIFF/WEBP images into
// composited RGBA frames in pure Go (solving FFmpeg's lack of animated WebP
// demuxing support).
func DecodeWebPFrames(webpData []byte) ([]image.Image, float64, error) {
	if len(webpData) < 16 || string(webpData[0:4]) != "RIFF" || string(webpData[8:12]) != "WEBP" {
		return nil, 0, fmt.Errorf("not a valid RIFF/WEBP payload")
	}

	var canvasW, canvasH int
	var bg color.NRGBA
	type rawANMF struct {
		x, y, w, h  int
		durMS       int
		disposeToBg bool
		noBlend     bool
		payload     []byte
	}
	var anmfs []rawANMF

	pos := 12
	for pos+8 <= len(webpData) {
		id := string(webpData[pos : pos+4])
		size := int(binary.LittleEndian.Uint32(webpData[pos+4 : pos+8]))
		start := pos + 8
		end := start + size
		if end > len(webpData) {
			break
		}
		chunk := webpData[start:end]
		switch id {
		case "VP8X":
			if len(chunk) >= 10 {
				canvasW = 1 + readUint24LE(chunk[4:7])
				canvasH = 1 + readUint24LE(chunk[7:10])
			}
		case "ANIM":
			if len(chunk) >= 4 {
				// WebP ANIM background color is stored in BGRA byte order.
				bg = color.NRGBA{R: chunk[2], G: chunk[1], B: chunk[0], A: chunk[3]}
			}
		case "ANMF":
			if len(chunk) > 16 {
				flags := chunk[15]
				anmfs = append(anmfs, rawANMF{
					x:           2 * readUint24LE(chunk[0:3]),
					y:           2 * readUint24LE(chunk[3:6]),
					w:           1 + readUint24LE(chunk[6:9]),
					h:           1 + readUint24LE(chunk[9:12]),
					durMS:       readUint24LE(chunk[12:15]),
					disposeToBg: (flags & 0x01) != 0,
					noBlend:     (flags & 0x02) != 0,
					payload:     chunk[16:],
				})
			}
		}
		pos = end + (size % 2)
	}

	// Static WebP: decode directly.
	if len(anmfs) == 0 {
		img, err := webp.Decode(bytes.NewReader(webpData))
		if err != nil {
			return nil, 0, err
		}
		return []image.Image{img}, 1, nil
	}

	if canvasW <= 0 || canvasH <= 0 {
		canvasW, canvasH = anmfs[0].w, anmfs[0].h
	}
	if canvasW <= 0 || canvasH <= 0 || canvasW > 4096 || canvasH > 4096 {
		return nil, 0, fmt.Errorf("invalid animated WebP canvas %dx%d", canvasW, canvasH)
	}

	canvas := image.NewNRGBA(image.Rect(0, 0, canvasW, canvasH))
	draw.Draw(canvas, canvas.Bounds(), image.NewUniform(bg), image.Point{}, draw.Src)

	frames := make([]image.Image, 0, len(anmfs))
	totalMS := 0
	for _, f := range anmfs {
		single := wrapWebPBitstream(f.payload, f.w, f.h)
		decoded, err := webp.Decode(bytes.NewReader(single))
		if err != nil {
			continue
		}
		dstRect := image.Rect(f.x, f.y, f.x+f.w, f.y+f.h).Intersect(canvas.Bounds())
		op := draw.Over
		if f.noBlend {
			op = draw.Src
		}
		draw.Draw(canvas, dstRect, decoded, decoded.Bounds().Min, op)

		snap := image.NewNRGBA(canvas.Bounds())
		copy(snap.Pix, canvas.Pix)
		frames = append(frames, snap)

		dur := f.durMS
		if dur <= 0 {
			dur = 80
		}
		totalMS += dur

		if f.disposeToBg {
			draw.Draw(canvas, dstRect, image.NewUniform(bg), image.Point{}, draw.Src)
		}
	}

	if len(frames) == 0 {
		return nil, 0, fmt.Errorf("animated WebP contained no decodable frames")
	}

	avgFPS := float64(len(frames)) / (float64(totalMS) / 1000.0)
	if avgFPS < 1 {
		avgFPS = 1
	} else if avgFPS > 30 {
		avgFPS = 30
	}
	return frames, avgFPS, nil
}

// WebPToPNG renders the first frame of any static or animated WebP sticker as PNG.
func WebPToPNG(webpData []byte) ([]byte, error) {
	frames, _, err := DecodeWebPFrames(webpData)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, frames[0]); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// WebPToMP4 converts any animated (or static) WebP sticker into a WhatsApp-ready
// H.264 MP4 video, returning the MP4 bytes, duration in seconds, and JPEG thumbnail.
func WebPToMP4(ctx context.Context, webpData []byte) ([]byte, uint32, []byte, error) {
	frames, avgFPS, err := DecodeWebPFrames(webpData)
	if err != nil {
		return nil, 0, nil, err
	}

	ffPath, cleanup, err := GetFFmpegPath()
	if err != nil {
		return nil, 0, nil, fmt.Errorf("ffmpeg unavailable: %w", err)
	}
	defer cleanup()

	tmpDir, err := os.MkdirTemp("", "nopebot-webp2mp4-*")
	if err != nil {
		return nil, 0, nil, err
	}
	defer os.RemoveAll(tmpDir)

	// Composite onto a white/dark opaque background so transparent stickers don't
	// encode with black artifacts in yuv420p.
	for i, fr := range frames {
		b := fr.Bounds()
		opaque := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
		draw.Draw(opaque, opaque.Bounds(), image.NewUniform(color.RGBA{18, 18, 22, 255}), image.Point{}, draw.Src)
		draw.Draw(opaque, opaque.Bounds(), fr, b.Min, draw.Over)
		var buf bytes.Buffer
		if err := png.Encode(&buf, opaque); err != nil {
			return nil, 0, nil, err
		}
		if err := os.WriteFile(filepath.Join(tmpDir, fmt.Sprintf("f%05d.png", i)), buf.Bytes(), 0600); err != nil {
			return nil, 0, nil, err
		}
	}

	fpsStr := strconv.FormatFloat(math.Round(avgFPS*10)/10, 'f', -1, 64)
	outPath := filepath.Join(tmpDir, "out.mp4")

	args := []string{"-y"}
	if len(frames) == 1 {
		// Static sticker -> 2s MP4 clip
		args = append(args, "-loop", "1", "-framerate", "10", "-i", filepath.Join(tmpDir, "f00000.png"), "-t", "2")
	} else {
		args = append(args, "-framerate", fpsStr, "-i", filepath.Join(tmpDir, "f%05d.png"))
	}
	args = append(args,
		"-c:v", "libx264",
		"-preset", "veryfast",
		"-pix_fmt", "yuv420p",
		"-movflags", "+faststart",
		"-vf", "scale=trunc(iw/2)*2:trunc(ih/2)*2",
		outPath,
	)

	if out, err := exec.CommandContext(ctx, ffPath, args...).CombinedOutput(); err != nil {
		return nil, 0, nil, fmt.Errorf("ffmpeg webp->mp4 failed: %v: %s", err, string(out))
	}

	mp4Bytes, err := os.ReadFile(outPath)
	if err != nil {
		return nil, 0, nil, err
	}
	thumb, secs := ExtractVideoMeta(outPath)
	return mp4Bytes, secs, thumb, nil
}
