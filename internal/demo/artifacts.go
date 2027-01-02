package demo

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
)

// The files the tidewater worker attaches to its questions to the owner, one of each type the artifact viewer shows
// (messaging.md, "The artifact viewer"): the HTML table (files.go), a markdown note, a chart, a PDF estimate and a
// log of a dry run.

// retentionNotes is the markdown note beside the retention table.
const retentionNotes = `# Raw event retention

Rollups keep **every hour forever**; this decides how long the raw station events stay.

| Window | Storage | Monthly cost |
|---|---|---|
| 30 days | 0.9 TB | $21 |
| 90 days | 2.7 TB | $62 |
| 1 year | 11 TB | $253 |

- A rollup bug found later than the window cannot be replayed.
- The nightly check verifies rollups older than 60 days.

Recommendation: ` + "`90 days`" + `.
`

// backfillDryRun is the log of the backfill's dry run, attached to the question about running it.
const backfillDryRun = `2027-01-01T16:02:11Z backfill dry-run window=2026-12-23T00:00Z..2027-01-01T00:00Z
2027-01-01T16:02:12Z hours=216 stations=412 rows_est=368.9M
2027-01-01T16:02:14Z primary load now=38% projected=77% (peak 09:00-17:00)
2027-01-01T16:02:14Z replica lag now=0.4s projected=3.1s
2027-01-01T16:02:15Z batches=216 batch_rows=1.71M est_duration=41m
2027-01-01T16:02:15Z locks none (append only, partitioned by hour)
2027-01-01T16:02:16Z dry-run done: no write made; run with --apply to backfill
`

// storageChart draws the raw events' storage by window as a bar chart, a PNG of 720×420.
func storageChart() []byte {
	img := image.NewRGBA(image.Rect(0, 0, 720, 420))
	fill := func(x0, y0, x1, y1 int, c color.RGBA) {
		for y := y0; y < y1; y++ {
			for x := x0; x < x1; x++ {
				img.SetRGBA(x, y, c)
			}
		}
	}
	fill(0, 0, 720, 420, color.RGBA{255, 255, 255, 255})
	for y := 60; y <= 360; y += 60 {
		fill(60, y, 680, y+1, color.RGBA{229, 231, 235, 255})
	}
	fill(60, 360, 680, 362, color.RGBA{156, 163, 175, 255})
	bars := []struct {
		height int
		c      color.RGBA
	}{{25, color.RGBA{153, 246, 228, 255}}, {74, color.RGBA{20, 184, 166, 255}}, {300, color.RGBA{15, 118, 110, 255}}}
	for i, b := range bars {
		x := 120 + i*190
		fill(x, 360-b.height, x+110, 360, b.c)
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

// costPDF is a one-page PDF of the windows' monthly cost.
func costPDF() []byte {
	lines := []string{"Raw event retention: monthly cost", "30 days    0.9 TB    $21", "90 days    2.7 TB    $62", "1 year     11 TB     $253"}
	var stream strings.Builder
	stream.WriteString("BT /F1 20 Tf 60 720 Td (" + lines[0] + ") Tj /F1 14 Tf")
	for _, l := range lines[1:] {
		stream.WriteString(" 0 -32 Td (" + l + ") Tj")
	}
	stream.WriteString(" ET")
	objs := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents 4 0 R /Resources << /Font << /F1 5 0 R >> >> >>",
		fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", stream.Len(), stream.String()),
		"<< /Type /Font /Subtype /Type1 /BaseFont /Courier >>",
	}
	var b strings.Builder
	b.WriteString("%PDF-1.4\n")
	offsets := make([]int, len(objs))
	for i, o := range objs {
		offsets[i] = b.Len()
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	xref := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(objs)+1)
	for _, o := range offsets {
		fmt.Fprintf(&b, "%010d 00000 n \n", o)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, xref)
	return []byte(b.String())
}

// askFiles writes a question's files under the checkout's docs directory and returns the paths it wrote: the
// retention question's table, note, chart and estimate, or the backfill question's dry run.
func askFiles(cwd string, retention bool) []string {
	files := map[string][]byte{"backfill-dry-run.log": []byte(backfillDryRun)}
	order := []string{"backfill-dry-run.log"}
	if retention {
		files = map[string][]byte{
			"retention.html":        []byte(retentionArtifact),
			"retention.md":          []byte(retentionNotes),
			"storage-by-window.png": storageChart(),
			"retention-cost.pdf":    costPDF(),
		}
		order = []string{"retention.md", "storage-by-window.png", "retention-cost.pdf", "retention.html"}
	}
	dir := filepath.Join(cwd, "docs")
	if os.MkdirAll(dir, 0o755) != nil {
		return nil
	}
	var paths []string
	for _, name := range order {
		path := filepath.Join(dir, name)
		if os.WriteFile(path, files[name], 0o644) == nil {
			paths = append(paths, path)
		}
	}
	return paths
}
