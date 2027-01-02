package messaging

import (
	"bytes"
	"context"
	_ "embed"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"os"
	"runtime"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/bkuberek/codeatc/internal/store"
)

func renderFixture(t *testing.T, raw []byte) (*Module, store.Attachment) {
	t.Helper()
	m := New()
	m.files = files{dir: t.TempDir()}
	a := store.Attachment{ID: "image", Filename: "review.png", MediaType: "image/png"}
	if err := os.WriteFile(m.files.path(a.ID), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return m, a
}

func blankPNG(t *testing.T, width, height int) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewRGBA(image.Rect(0, 0, width, height))); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

//go:embed testdata/notes-progressive.jpg
var progressiveNoteJPEG []byte

func TestNoteRenderCompletedWorkReleasesCapacity(t *testing.T) {
	previous := runtime.GOMAXPROCS(2)
	t.Cleanup(func() { runtime.GOMAXPROCS(previous) })
	m, a := renderFixture(t, blankPNG(t, 1, 1))
	done := make(chan error, 2)
	for range 2 {
		go func() {
			for range 256 {
				if _, err := m.renderPins(t.Context(), a, nil); err != nil {
					done <- err
					return
				}
			}
			done <- nil
		}()
	}
	for range 2 {
		if err := <-done; err != nil {
			t.Errorf("completed work retained render capacity: %v", err)
		}
	}
}

func TestNoteRenderRejectsRepeatedJPEGScans(t *testing.T) {
	raw := RepeatedScanJPEGForTest()
	m, a := renderFixture(t, raw)
	m.decodeImage = func(io.Reader) (image.Image, string, error) {
		t.Error("scan bomb reached decoder")
		return nil, "", nil
	}
	_, err := m.renderPins(t.Context(), a, nil)
	if err == nil || !strings.Contains(err.Error(), "64 scans") {
		t.Fatalf("render = %v", err)
	}
}

func TestNoteRenderScalesAndPreservesOffsetGIF(t *testing.T) {
	t.Run("scale", func(t *testing.T) {
		m, a := renderFixture(t, blankPNG(t, 3000, 150))
		raw, err := m.renderPins(t.Context(), a, []numberedPin{{1, 0.75, 0.5}})
		if err != nil {
			t.Fatal(err)
		}
		img, err := jpeg.Decode(bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		if img.Bounds().Dx() != 2048 || img.Bounds().Dy() != 102 {
			t.Fatal(img.Bounds())
		}
		red, green, _, _ := img.At(1527, 50).RGBA()
		if red < green*2 {
			t.Fatal("pin missing at scaled position")
		}
	})
	t.Run("offset", func(t *testing.T) {
		palette := color.Palette{color.White, color.RGBA{0, 0, 220, 255}}
		frame := image.NewPaletted(image.Rect(100, 100, 200, 200), palette)
		for y := 100; y < 200; y++ {
			for x := 100; x < 200; x++ {
				frame.SetColorIndex(x, y, 1)
			}
		}
		var b bytes.Buffer
		if err := gif.EncodeAll(&b, &gif.GIF{Image: []*image.Paletted{frame}, Delay: []int{0}, Config: image.Config{ColorModel: palette, Width: 200, Height: 200}}); err != nil {
			t.Fatal(err)
		}
		m, a := renderFixture(t, b.Bytes())
		raw, err := m.renderPins(t.Context(), a, []numberedPin{{1, 0.75, 0.75}})
		if err != nil {
			t.Fatal(err)
		}
		img, err := jpeg.Decode(bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		r, g, blue, _ := img.At(120, 120).RGBA()
		if blue < r*2 || blue < g*2 {
			t.Fatal("offset frame moved")
		}
		r, g, blue, _ = img.At(30, 30).RGBA()
		if r < 60000 || g < 60000 || blue < 60000 {
			t.Fatal("logical screen background moved")
		}
		r, g, _, _ = img.At(149, 144).RGBA()
		if r < g*2 {
			t.Fatal("pin missing on offset frame")
		}
	})
}

func TestNoteRenderRecoversDecoderPanic(t *testing.T) {
	m, a := renderFixture(t, blankPNG(t, 32, 32))
	m.decodeImage = func(io.Reader) (image.Image, string, error) { panic("decoder failure") }
	raw, err := m.renderPins(t.Context(), a, nil)
	if err == nil || len(raw) != 0 || !strings.Contains(err.Error(), "panicked") {
		t.Fatalf("render = %d %v", len(raw), err)
	}
	entries, err := os.ReadDir(m.files.dir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("files = %v %v", entries, err)
	}
}

func TestNoteRenderTimeoutRetainsConcurrencySlot(t *testing.T) {
	m, a := renderFixture(t, blankPNG(t, 32, 32))
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		started := make(chan struct{}, 2)
		ended := make(chan struct{}, 2)
		m.decodeImage = func(r io.Reader) (image.Image, string, error) {
			started <- struct{}{}
			<-release
			defer func() { ended <- struct{}{} }()
			return image.Decode(r)
		}
		done := make(chan error, 2)
		for range 2 {
			go func() { _, err := m.renderPins(context.Background(), a, nil); done <- err }()
		}
		<-started
		<-started
		synctest.Wait()
		_, err := m.renderPins(t.Context(), a, nil)
		if err == nil || !strings.Contains(err.Error(), "capacity") {
			t.Fatalf("capacity = %v", err)
		}
		// Fake time advances to each render deadline while the decoders remain held.
		for range 2 {
			if err := <-done; err == nil || !strings.Contains(err.Error(), "timed out") {
				t.Fatalf("deadline = %v", err)
			}
		}
		_, err = m.renderPins(t.Context(), a, nil)
		if err == nil || !strings.Contains(err.Error(), "capacity") {
			t.Fatalf("timed-out work lost admission: %v", err)
		}
		close(release)
		<-ended
		<-ended
		synctest.Wait()
		if len(m.renders) != 0 {
			t.Fatal("render slots leaked")
		}
	})
}
