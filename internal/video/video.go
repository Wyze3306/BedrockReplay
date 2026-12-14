// Package video writes rendered frames to a video file through ffmpeg, or to PNG files.
package video

import (
	"fmt"
	"image"
	"image/png"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Writer receives frames.
type Writer interface {
	WriteFrame(img *image.RGBA) error
	Close() error
}

// Options configures the output.
type Options struct {
	Width, Height int
	FPS           int
	CRF           int    // x264 quality (lower is better, 18 is visually lossless)
	Preset        string // x264 preset
	Audio         string // optional audio file to mux in
	Filter        string // optional ffmpeg video filter (e.g. "scale=1080:1920:flags=lanczos")
	Log           io.Writer
}

// Create opens a writer for path:
//   - a path with a %d verb, or ending in "/", writes numbered PNG files;
//   - anything else is encoded with ffmpeg (H.264 for .mp4/.mkv/.mov, VP9 for .webm, GIF for .gif).
func Create(path string, o Options) (Writer, error) {
	if strings.HasSuffix(path, "/") || strings.Contains(path, "%") {
		if strings.HasSuffix(path, "/") {
			path += "frame_%05d.png"
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return nil, err
		}
		return &pngWriter{pattern: path}, nil
	}
	ff, err := exec.LookPath("ffmpeg")
	if err != nil {
		return nil, fmt.Errorf("ffmpeg not found in PATH: install it, or write PNG frames with -o frames/")
	}
	if o.FPS <= 0 {
		o.FPS = 30
	}
	if o.CRF == 0 {
		o.CRF = 18
	}
	if o.Preset == "" {
		o.Preset = "medium"
	}
	args := []string{"-hide_banner", "-loglevel", "error", "-y",
		"-f", "rawvideo", "-pix_fmt", "rgba", "-s", fmt.Sprintf("%dx%d", o.Width, o.Height),
		"-r", fmt.Sprint(o.FPS), "-i", "-"}
	if o.Audio != "" {
		args = append(args, "-i", o.Audio, "-shortest")
	}
	switch strings.ToLower(filepath.Ext(path)) {
	case ".webm":
		args = append(args, "-c:v", "libvpx-vp9", "-crf", fmt.Sprint(o.CRF+12), "-b:v", "0", "-pix_fmt", "yuv420p")
	case ".gif":
		args = append(args, "-vf", "split[a][b];[a]palettegen=stats_mode=diff[p];[b][p]paletteuse=dither=bayer:bayer_scale=4")
	default:
		if o.Filter != "" {
			args = append(args, "-vf", o.Filter)
		}
		if o.Audio != "" {
			args = append(args, "-c:a", "aac", "-b:a", "192k")
		}
		args = append(args, "-c:v", "libx264", "-preset", o.Preset, "-crf", fmt.Sprint(o.CRF),
			"-pix_fmt", "yuv420p", "-movflags", "+faststart")
	}
	args = append(args, path)
	cmd := exec.Command(ff, args...)
	if o.Log != nil {
		cmd.Stderr = o.Log
	} else {
		cmd.Stderr = os.Stderr
	}
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return &ffmpegWriter{cmd: cmd, in: in, w: o.Width, h: o.Height}, nil
}

type ffmpegWriter struct {
	cmd  *exec.Cmd
	in   io.WriteCloser
	w, h int
}

func (f *ffmpegWriter) WriteFrame(img *image.RGBA) error {
	if img.Bounds().Dx() != f.w || img.Bounds().Dy() != f.h {
		return fmt.Errorf("frame size %v, expected %dx%d", img.Bounds().Size(), f.w, f.h)
	}
	if img.Stride == f.w*4 {
		_, err := f.in.Write(img.Pix[:f.w*f.h*4])
		return err
	}
	for y := 0; y < f.h; y++ {
		if _, err := f.in.Write(img.Pix[y*img.Stride : y*img.Stride+f.w*4]); err != nil {
			return err
		}
	}
	return nil
}

func (f *ffmpegWriter) Close() error {
	f.in.Close()
	return f.cmd.Wait()
}

type pngWriter struct {
	pattern string
	n       int
}

func (p *pngWriter) WriteFrame(img *image.RGBA) error {
	f, err := os.Create(fmt.Sprintf(p.pattern, p.n))
	if err != nil {
		return err
	}
	p.n++
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	if err := enc.Encode(f, img); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

func (p *pngWriter) Close() error { return nil }

// SavePNG writes a single image.
func SavePNG(path string, img image.Image) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	if err := png.Encode(f, img); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}
