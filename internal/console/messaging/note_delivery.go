package messaging

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	_ "image/gif" // Register GIF decoding for annotated attachments.
	"image/jpeg"
	_ "image/png" // Register PNG decoding for annotated attachments.
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	xdraw "golang.org/x/image/draw"
	_ "golang.org/x/image/webp" // Register WebP decoding for annotated attachments.

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// AnswerWithNotes keeps the owner's drafts, answer and generated files atomic.
func (m *Module) AnswerWithNotes(ctx context.Context, id string, index int, comment string, include bool, source string) (store.Request, error) {
	var out store.Request
	var generated []string
	var drafts []store.Annotation
	var err error
	if include {
		drafts, err = m.st.RequestAnnotationDrafts(ctx, id)
		if err != nil {
			return out, err
		}
	}
	prepared, err := m.prepareNotes(ctx, drafts, protocol.MaxAttachments)
	if err != nil {
		return out, err
	}
	err = m.st.InTx(ctx, func(ctx context.Context, tx *store.Tx) error {
		request, err := tx.GetRequest(ctx, id)
		if err != nil {
			return err
		}
		if !request.Open() {
			out = request
			return store.ErrRequestClosed
		}
		if index < 0 || index >= len(request.Options) {
			return protocol.Invalid("unknown option")
		}
		body := protocol.AnswerBody(id, request.Options[index], "the owner", comment)
		body, files, notes, err := m.noteFiles(ctx, tx, prepared, body, &generated)
		if err != nil {
			return err
		}
		var extra *store.RequestNotes
		if len(notes) > 0 {
			extra = &store.RequestNotes{Body: body, Attachments: files, Annotations: notes}
		}
		out, err = tx.AnswerRequest(ctx, id, store.RequestAnswer{Index: index, Comment: comment, Owner: m.owner, Notes: extra, Source: source})
		return err
	})
	if err != nil {
		for _, id := range generated {
			m.files.remove(id)
		}
	}
	return out, err
}

func noteLocation(n store.Annotation) string {
	switch n.Anchor {
	case "point":
		where := fmt.Sprintf("pinned at %.4f, %.4f", *n.X, *n.Y)
		if n.Page != nil {
			where += fmt.Sprintf(" on page %d", *n.Page)
		}
		return where
	case "page":
		return fmt.Sprintf("page %d", *n.Page)
	case "line":
		return fmt.Sprintf("line %d", *n.Line)
	case "quote":
		return strconv.Quote(*n.Quote)
	default:
		return "whole file"
	}
}

type noteFile struct {
	name string
	raw  []byte
}
type noteDelivery struct {
	notes   []store.Annotation
	lines   []string
	files   []noteFile
	omitted string
	slots   int
}

// prepareNotes does all decoding and rendering before acquiring the store writer.
func (m *Module) prepareNotes(ctx context.Context, notes []store.Annotation, slots int) (*noteDelivery, error) {
	p := &noteDelivery{notes: notes, slots: slots}
	if len(notes) == 0 {
		return p, nil
	}
	attachments := map[string]store.Attachment{}
	var order []string
	var document strings.Builder
	document.WriteString("# Notes\n\n")
	for i, n := range notes {
		a, ok := attachments[n.AttachmentID]
		if !ok {
			var err error
			a, err = m.st.NoteAttachment(ctx, n.AttachmentID)
			if err != nil {
				return nil, err
			}
			attachments[a.ID] = a
			order = append(order, a.ID)
		}
		line := fmt.Sprintf("%d. %s, %s: %s\n", i+1, a.Filename, noteLocation(n), n.Text)
		p.lines = append(p.lines, line)
		document.WriteString(line)
	}
	if slots <= 0 {
		return p, nil
	}
	if err := m.files.ensure(); err != nil {
		return nil, err
	}
	renderContext, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var omitted []string
	for _, id := range order {
		a := attachments[id]
		var pins []numberedPin
		for i, n := range notes {
			if n.AttachmentID == id && n.Anchor == "point" && strings.HasPrefix(a.MediaType, "image/") {
				pins = append(pins, numberedPin{number: i + 1, x: *n.X, y: *n.Y})
			}
		}
		if len(pins) == 0 {
			continue
		}
		switch {
		case a.MediaType == "image/heic":
			omitted = append(omitted, a.Filename+" (HEIC: text-only notes)")
		case len(p.files) >= slots-1:
			omitted = append(omitted, a.Filename+" (attachment slots full)")
		default:
			raw, err := m.renderPins(renderContext, a, pins)
			if err != nil {
				omitted = append(omitted, a.Filename+" ("+err.Error()+")")
				continue
			}
			if len(raw) > protocol.MaxAttachmentBytes {
				omitted = append(omitted, a.Filename+" (rendered image exceeds attachment limit)")
				continue
			}
			name := strings.TrimSuffix(a.Filename, filepath.Ext(a.Filename)) + "-annotated.jpg"
			p.files = append(p.files, noteFile{name, raw})
		}
	}
	if len(omitted) > 0 {
		p.omitted = "\nImages not attached as annotated copies: " + strings.Join(omitted, ", ") + ".\n"
		document.WriteString(p.omitted)
	}
	if document.Len() > protocol.MaxAttachmentBytes {
		return nil, protocol.NewError(protocol.CodeTooLarge, "notes.md exceeds the attachment size limit")
	}
	p.files = append([]noteFile{{"notes.md", []byte(document.String())}}, p.files...)
	return p, nil
}

// noteFiles writes only prepared bytes and returns the notes actually delivered.
func (m *Module) noteFiles(ctx context.Context, tx *store.Tx, p *noteDelivery, body string, generated *[]string) (string, []string, []store.Annotation, error) {
	if p == nil || len(p.notes) == 0 {
		return body, nil, nil, nil
	}
	shown := 0
	text := ""
	reserve := len(fmt.Sprintf("\n%d notes; %d shown here, all in notes.md. notes.md and annotated copies were not attached for lack of room:\n", len(p.notes), len(p.notes))) + len(p.omitted)
	var delivered []store.Annotation
	for i, line := range p.lines {
		if len(body)+reserve+len(text)+len(line) <= protocol.MaxMessageBody {
			text += line
			shown++
			delivered = append(delivered, p.notes[i])
		}
	}
	summary := fmt.Sprintf("\n%d notes; %d shown here, all in notes.md:\n", len(p.notes), shown)
	if p.slots <= 0 {
		summary = fmt.Sprintf("\n%d notes; %d shown here. notes.md and annotated copies were not attached for lack of room:\n", len(p.notes), shown)
	}
	if len(body)+len(summary)+len(text)+len(p.omitted) <= protocol.MaxMessageBody {
		body += summary + text + p.omitted
	} else {
		delivered = nil
	}
	var ids []string
	for _, file := range p.files {
		id, err := m.stageNoteFile(ctx, tx, file.name, file.raw, generated)
		if err != nil {
			return "", nil, nil, err
		}
		ids = append(ids, id)
	}
	if len(ids) > 0 {
		delivered = p.notes
	}
	return body, ids, delivered, nil
}

func (m *Module) stageNoteFile(ctx context.Context, tx *store.Tx, name string, raw []byte, generated *[]string) (string, error) {
	id := tx.NewID()
	got, err := m.files.receive(id, protocol.SanitizeFilename(name), bytes.NewReader(raw))
	if err != nil {
		return "", err
	}
	*generated = append(*generated, id)
	_, err = tx.CreateAttachment(ctx, store.NewAttachment{ID: id, Filename: got.filename, MediaType: got.media, SizeBytes: got.size, SHA256: got.sha, UploadedByKind: protocol.FromOwner, UploadedByID: m.owner})
	return id, err
}

type numberedPin struct {
	number int
	x, y   float64
}

// renderPins retains admission until timed-out work exits.
func (m *Module) renderPins(ctx context.Context, a store.Attachment, pins []numberedPin) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if ctx.Err() != nil {
		return nil, fmt.Errorf("image render timed out")
	}
	select {
	case m.renders <- struct{}{}:
	default:
		return nil, fmt.Errorf("render capacity exhausted")
	}
	type result struct {
		raw []byte
		err error
	}
	done := make(chan result, 1)
	go func() {
		raw, err := m.renderImage(ctx, a, pins)
		// Publish completion only after the next render can reuse this slot.
		<-m.renders
		done <- result{raw, err}
	}()
	select {
	case <-ctx.Done():
		return nil, fmt.Errorf("image render timed out")
	case r := <-done:
		return r.raw, r.err
	}
}

// renderImage never creates files, including when a decoder panics.
func (m *Module) renderImage(ctx context.Context, a store.Attachment, pins []numberedPin) (raw []byte, err error) {
	defer func() {
		if recover() != nil {
			raw = nil
			err = fmt.Errorf("image decoder panicked")
		}
	}()
	f, err := os.Open(m.files.path(a.ID))
	if err != nil {
		return nil, fmt.Errorf("image unavailable")
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, protocol.MaxAttachmentBytes+1))
	if err != nil || len(data) > protocol.MaxAttachmentBytes {
		return nil, fmt.Errorf("image exceeds attachment limit")
	}
	if bytes.HasPrefix(data, []byte{0xff, 0xd8}) && bytes.Count(data, []byte{0xff, 0xda}) > 64 {
		return nil, fmt.Errorf("JPEG exceeds 64 scans")
	}
	config, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("image header cannot be decoded")
	}
	if config.Width < 1 || config.Height < 1 || int64(config.Width)*int64(config.Height) > 16_000_000 {
		return nil, fmt.Errorf("image exceeds 16 million pixels")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	decode := image.Decode
	if m.decodeImage != nil {
		decode = m.decodeImage
	}
	src, _, err := decode(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("image cannot be decoded")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	width, height := config.Width, config.Height
	if max(width, height) > 2048 {
		width = max(1, width*2048/max(config.Width, config.Height))
		height = max(1, height*2048/max(config.Width, config.Height))
	}
	dst := image.NewRGBA(image.Rect(0, 0, width, height))
	draw.Draw(dst, dst.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
	// Use the logical screen so offset GIF frames retain their positions.
	xdraw.ApproxBiLinear.Scale(dst, dst.Bounds(), src, image.Rect(0, 0, config.Width, config.Height), draw.Over, nil)
	for _, pin := range pins {
		drawPin(dst, pin)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var out bytes.Buffer
	if err := jpeg.Encode(&out, dst, &jpeg.Options{Quality: 85}); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// A tiny bitmap digit font keeps generated pins independent of system fonts.
var pinDigits = [10][5]string{
	{"111", "101", "101", "101", "111"}, {"010", "110", "010", "010", "111"},
	{"111", "001", "111", "100", "111"}, {"111", "001", "111", "001", "111"},
	{"101", "101", "111", "001", "001"}, {"111", "100", "111", "001", "111"},
	{"111", "100", "111", "101", "111"}, {"111", "001", "010", "010", "010"},
	{"111", "101", "111", "101", "111"}, {"111", "101", "111", "001", "111"},
}

func drawPin(dst *image.RGBA, p numberedPin) {
	x := int(p.x * float64(dst.Bounds().Dx()-1))
	y := int(p.y * float64(dst.Bounds().Dy()-1))
	label := strconv.Itoa(p.number)
	radius := max(12, len(label)*4+3)
	for dy := -radius; dy <= radius; dy++ {
		for dx := -radius; dx <= radius; dx++ {
			if dx*dx+dy*dy <= radius*radius {
				c := color.RGBA{200, 45, 30, 255}
				if dx*dx+dy*dy > (radius-2)*(radius-2) {
					c = color.RGBA{255, 255, 255, 255}
				}
				dst.SetRGBA(x+dx, y+dy, c)
			}
		}
	}
	for i, digit := range label {
		for row, bits := range pinDigits[digit-'0'] {
			for col, bit := range bits {
				if bit == '1' {
					for sy := range 2 {
						for sx := range 2 {
							dst.SetRGBA(x-len(label)*4+i*8+col*2+sx, y-5+row*2+sy, color.RGBA{255, 255, 255, 255})
						}
					}
				}
			}
		}
	}
}
