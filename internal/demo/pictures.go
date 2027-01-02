package demo

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// mockScreen draws an invented screenshot of a small interface, for the files the demo's sessions attach to their
// messages to the owner: a card with a title bar, a field in the accent colour and rows of placeholder text. Nothing
// in it is text, so it needs no font.
func mockScreen(accent color.RGBA, rows int, seed int) []byte {
	const w, h = 640, 400
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	fill := func(r image.Rectangle, c color.Color) {
		draw.Draw(img, r, &image.Uniform{C: c}, image.Point{}, draw.Src)
	}
	fill(img.Bounds(), color.RGBA{0xf3, 0xf5, 0xf9, 0xff})
	card := image.Rect(40, 32, w-40, h-32)
	fill(card, color.White)
	fill(image.Rect(card.Min.X, card.Min.Y, card.Max.X, card.Min.Y+1), color.RGBA{0xdd, 0xe2, 0xec, 0xff})
	ink := color.RGBA{0x1f, 0x29, 0x37, 0xff}
	soft := color.RGBA{0xc9, 0xd1, 0xdf, 0xff}
	fill(image.Rect(64, 56, 64+150, 66), ink)
	fill(image.Rect(64, 74, 64+300, 80), soft)
	// the field, outlined in the accent colour
	field := image.Rect(64, 96, w-64, 128)
	fill(field, accent)
	fill(field.Inset(2), color.White)
	fill(image.Rect(76, 108, 76+60, 116), soft)
	for i := range rows {
		y := 146 + i*40
		fill(image.Rect(64, y, 64+22, y+22), color.RGBA{0xe6, 0xea, 0xf2, 0xff})
		width := 180 + (seed*37+i*53)%160
		fill(image.Rect(100, y+3, 100+width, y+11), color.RGBA{0xd5, 0xdb, 0xe6, 0xff})
		fill(image.Rect(100, y+15, 100+width/2, y+20), color.RGBA{0xe6, 0xea, 0xf2, 0xff})
	}
	var out bytes.Buffer
	_ = png.Encode(&out, img)
	return out.Bytes()
}

// ownerReport is what a busy worker tells the owner, once, with a screenshot: the Inbox's conversations with files
// (demo.md, "Live story"). With a reply, the owner answers through the owner API and the worker answers back with a
// second version, so the conversation has both sides.
type ownerReport struct {
	round    int
	file     string
	accent   color.RGBA
	rows     int
	body     string
	reply    string
	followUp string
}

var ownerReports = map[string]ownerReport{
	"lumen-024": {round: 0, file: "datepicker-keys.png", accent: color.RGBA{0xa8, 0x55, 0xf7, 0xff}, rows: 5,
		body:     "Keyboard map for the date picker\n\nArrows move a day, Home and End the week, PageUp and PageDown a month. The attached screenshot shows the focus ring on each cell. Should Shift+PageUp move a year, as the WAI pattern does?",
		reply:    "Yes, Shift+PageUp moves a year. And keep the focus ring inside the cell; it clips at the grid's edge.",
		followUp: "v2 attached: the focus ring sits inside the cell now, and Shift+PageUp and Shift+PageDown move a year. Should Home and End also wrap to the previous and next week?"},
	"quill-7": {round: 1, file: "search-index.png", accent: color.RGBA{0xf5, 0x9e, 0x0b, 0xff}, rows: 4,
		body: "Found why the search index build stalls\n\nThe WASM worker is started before the index file finishes downloading, so it reads a partial file and waits forever. Starting it on the download's end fixes it; the attached screenshot is the search box with results after the fix. Shall I also cache the index between builds?"},
}

// reportToOwner sends a session's report to the owner in the round it is due: a screenshot written into the
// session's checkout under docs/, then the message, then, when the report has one, the owner's reply and the
// worker's answer to it with a second version of the screenshot.
func reportToOwner(p *play, key string, round int) {
	r, ok := ownerReports[key]
	if !ok || round != r.round {
		return
	}
	cwd := p.cwd()
	if cwd == "" {
		return
	}
	shot := func(seed int) []string {
		path := filepath.Join(cwd, "docs", r.file)
		if os.MkdirAll(filepath.Dir(path), 0o755) != nil || os.WriteFile(path, mockScreen(r.accent, r.rows, seed), 0o644) != nil {
			return nil
		}
		return []string{path}
	}
	p.tool("atc_send", "Messaging the owner: "+firstLineOf(r.body))
	id := p.sendOwner(r.body, "", shot(1))
	if id == "" || r.reply == "" || p.d.owner == nil || !p.sleep(15*time.Second) {
		return
	}
	var sent protocol.SendReply
	if err := p.d.owner.call(p.ctx, http.MethodPost, "/v1/messages", map[string]any{"id": protocol.NewULID(), "reply_to": id, "body": r.reply, "kind": "answer"}, &sent); err != nil || len(sent.Messages) == 0 {
		p.d.log.Debug("demo: the owner's reply was refused", "error", err)
		return
	}
	if !p.sleep(20 * time.Second) {
		return
	}
	p.sendOwner(r.followUp, sent.Messages[0].ID, shot(2))
}
