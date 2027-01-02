package messaging

import (
	"bytes"
	"image"
	"io"
)

// WithTestImageDecoder lets route tests hold or panic a decoder without timing assumptions.
func WithTestImageDecoder(decode func(io.Reader) (image.Image, string, error)) Option {
	return func(m *Module) { m.decodeImage = decode }
}

// RepeatedScanJPEGForTest repeats the last AC scan of an original progressive fixture.
func RepeatedScanJPEGForTest() []byte {
	start := bytes.LastIndex(progressiveNoteJPEG, []byte{0xff, 0xda})
	scan := progressiveNoteJPEG[start : len(progressiveNoteJPEG)-2]
	raw := append([]byte{}, progressiveNoteJPEG[:len(progressiveNoteJPEG)-2]...)
	raw = append(raw, bytes.Repeat(scan, 500)...)
	return append(raw, 0xff, 0xd9)
}
