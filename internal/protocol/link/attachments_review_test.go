package link

import (
	"bytes"
	"io"
	"mime/multipart"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/bkuberek/codeatc/internal/protocol"
)

func TestUploadOmitsUnsafeSourcePathBeforeMultipartHeaders(t *testing.T) {
	sources := []string{"/home/user/plan.md\r\nX-Injected: yes", "/" + strings.Repeat("a", protocol.MaxAttachmentSourcePathBytes), "/home/user/\xffplan.md"}
	for r := rune(0); r <= 159; r++ {
		if r < 32 || r >= 127 {
			sources = append(sources, "/home/user/"+string(r)+"plan.md")
		}
	}
	sources = append(sources, "/home/user/plan.md", "/"+strings.Repeat("a", protocol.MaxAttachmentSourcePathBytes-1), "/home/user/計画.md")
	for _, source := range sources {
		var body bytes.Buffer
		form := multipart.NewWriter(&body)
		if err := writeUpload(form, protocol.SendFrom{Kind: protocol.FromOwner}, []Upload{{Name: "plan.md", SourcePath: source, Body: strings.NewReader("# Plan")}}); err != nil {
			t.Fatal(err)
		}
		reader := multipart.NewReader(&body, form.Boundary())
		from, err := reader.NextPart()
		if err != nil || from.FormName() != protocol.FormFrom {
			t.Fatal("sender part missing")
		}
		file, err := reader.NextPart()
		if err != nil {
			t.Fatal(err)
		}
		got, err := io.ReadAll(file)
		if err != nil || string(got) != "# Plan" || file.FileName() != "plan.md" || len(file.Header) > 3 || file.Header.Get("X-Injected") != "" {
			t.Fatal("source path changed multipart headers or file bytes")
		}
		safe := utf8.ValidString(source) && len(source) <= protocol.MaxAttachmentSourcePathBytes && !strings.ContainsAny(source, "\r\n\t\x00")
		for _, r := range source {
			if r < 32 || r >= 127 && r <= 159 {
				safe = false
			}
		}
		want := ""
		if safe {
			want = source
		}
		if file.Header.Get("Atc-Source-Path") != want {
			t.Fatal("source metadata was not omitted or preserved as required")
		}
		if _, err := reader.NextPart(); err != io.EOF {
			t.Fatal("source path injected extra parts")
		}
	}
}
