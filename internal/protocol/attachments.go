package protocol

import (
	"bytes"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// The routes of attachments (messaging.md, "Attachments"; worker-protocol.md, "Attachments"). The machine routes
// carry the daemon's Bearer credential and the epoch in the Lab-Epoch header; their bodies are multipart and raw
// bytes, the two exceptions to the JSON of the common rules. The owner routes are the browser's (console-api.md).
const (
	// PatternUploadAttachments is the route atcd uploads the files of a send to, before it forwards the send.
	PatternUploadAttachments = "POST /v1/machines/{id}/attachments"
	// PatternDownloadAttachment is the route atcd fetches the file of a message to one of its sessions from.
	PatternDownloadAttachment = "GET /v1/machines/{id}/attachments/{attachment_id}"

	// PathOwnerAttachments is where the owner uploads files (POST) and reads one back (GET with an ID).
	PathOwnerAttachments = "/v1/attachments"
)

// The limits of attachments (messaging.md, "Attachments").
const (
	// MaxAttachmentBytes is the largest file, 10 MiB.
	MaxAttachmentBytes = 10 << 20
	// MaxAttachments is the most files one message carries.
	MaxAttachments = 5
	// AttachmentRetention is how long the console keeps a file after its upload, and atcd its copy.
	AttachmentRetention = 7 * 24 * time.Hour
	// AttachmentStagedFor is how long an uploaded file waits for the send that names it before it is deleted.
	AttachmentStagedFor = time.Hour
	// MaxFilenameBytes is the longest file name the console keeps.
	MaxFilenameBytes = 128
	// MaxAttachmentSourcePathBytes bounds optional owner-only source metadata.
	MaxAttachmentSourcePathBytes = 2048
	// FormFile is the multipart field of a file, and FormFrom the one that says who uploads on a machine route.
	FormFile = "file"
	FormFrom = "from"
)

// The media types a file may have, by what its content is. The console sniffs every file and never takes the
// type a client names.
const (
	MediaPNG       = "image/png"
	MediaJPEG      = "image/jpeg"
	MediaWebP      = "image/webp"
	MediaGIF       = "image/gif"
	MediaHEIC      = "image/heic"
	MediaPlainText = "text/plain"
	MediaPDF       = "application/pdf"
	// MediaMarkdown and MediaHTML are text that a file's name refines (release A2): a sniffed text/plain named .md
	// or .markdown is markdown, one named .html or .htm is HTML, and content that sniffs as HTML is HTML.
	MediaMarkdown = "text/markdown"
	MediaHTML     = "text/html"
)

// AttachmentMediaTypes lists the media types an attachment may have.
var AttachmentMediaTypes = []string{MediaPNG, MediaJPEG, MediaWebP, MediaGIF, MediaHEIC, MediaPlainText, MediaPDF, MediaMarkdown, MediaHTML}

// AttachmentTypesText names the allowed types for a refusal's message.
const AttachmentTypesText = "a PNG, JPEG, WebP, GIF or HEIC image, a plain text, markdown or HTML file, or a PDF"

// IsText says whether a media type is one of the text types, which are served with a charset.
func IsText(media string) bool { return strings.HasPrefix(media, "text/") }

// MediaTypeOf is the media type of a file from its first bytes and its name (messaging.md, "Attachments"): the
// content's type (SniffMediaType), and for a sniffed text/plain the name's refinement to markdown or HTML. Content
// that sniffs as HTML is HTML whatever its name, and no name turns other content into text. It returns false for a
// type no attachment may have.
func MediaTypeOf(head []byte, name string) (string, bool) {
	media, ok := SniffMediaType(head)
	if !ok || media != MediaPlainText {
		return media, ok
	}
	ext := strings.ToLower(filepath.Ext(name))
	switch ext {
	case ".md", ".markdown":
		return MediaMarkdown, true
	case ".html", ".htm":
		return MediaHTML, true
	}
	return media, true
}

// IsImage says whether a media type is one of the image types, which the browser shows inline.
func IsImage(media string) bool { return strings.HasPrefix(media, "image/") }

// IsViewable says whether a file has the view route (PathViewSuffix): a PDF or an image.
func IsViewable(media string) bool { return media == MediaPDF || IsImage(media) }

// heifBrands are the major brands of the ISO base media file format that are HEIF still images.
var heifBrands = []string{"heic", "heix", "heim", "heis", "hevc", "hevx", "mif1", "msf1"}

// SniffMediaType returns the media type of a file from its first bytes (512 are enough), and false for a type
// that no attachment may have. It reads the content only: http.DetectContentType's sniffing, and the ftyp box
// of HEIF, which that does not know.
func SniffMediaType(head []byte) (string, bool) {
	if len(head) >= 12 && bytes.Equal(head[4:8], []byte("ftyp")) {
		brand := string(head[8:12])
		for _, b := range heifBrands {
			if brand == b {
				return MediaHEIC, true
			}
		}
		return "", false
	}
	media := http.DetectContentType(head)
	if i := strings.IndexByte(media, ';'); i >= 0 {
		media = strings.TrimSpace(media[:i])
	}
	for _, allowed := range AttachmentMediaTypes {
		if media == allowed {
			return media, true
		}
	}
	return "", false
}

// SanitizeFilename keeps the last element of a name a client gave, without separators, control characters or a
// leading dot, cut to MaxFilenameBytes on a character boundary with its extension kept. A name with nothing left
// is "attachment".
func SanitizeFilename(name string) string {
	name = strings.ReplaceAll(name, "\\", "/")
	if i := strings.LastIndexByte(name, '/'); i >= 0 {
		name = name[i+1:]
	}
	name = strings.Map(func(r rune) rune {
		switch {
		case r == utf8.RuneError, unicode.IsControl(r), r == ':', r == '"', r == '<', r == '>', r == '|', r == '?', r == '*':
			return '_'
		case unicode.IsSpace(r):
			return ' '
		}
		return r
	}, name)
	if len(name) > MaxFilenameBytes {
		ext := filepath.Ext(name)
		if len(ext) > 16 {
			ext = ""
		}
		stem := name[:MaxFilenameBytes-len(ext)]
		for !utf8.ValidString(stem) {
			stem = stem[:len(stem)-1]
		}
		name = stem + ext
	}
	// Trimmed after the cut, so that the name is its own sanitized name (Attachment.Validate relies on it).
	for {
		trimmed := strings.TrimLeft(strings.TrimSpace(name), ".")
		if trimmed == name {
			break
		}
		name = trimmed
	}
	if name == "" {
		return "attachment"
	}
	return name
}

// Attachment is one file of a message: what the desired-state item of the message lists, what an upload answers,
// and what atcd checks the bytes it fetched against.
type Attachment struct {
	ID        string `json:"id"`
	Filename  string `json:"filename"`
	MediaType string `json:"media_type"`
	SizeBytes int64  `json:"size_bytes"`
	// SHA256 is the lowercase hexadecimal SHA-256 of the bytes.
	SHA256 string `json:"sha256"`
}

// Validate checks an attachment.
func (a Attachment) Validate() error {
	switch {
	case !ValidULID(a.ID):
		return errors.New("an attachment's id is a ULID")
	case a.Filename == "" || a.Filename != SanitizeFilename(a.Filename):
		return errors.New("an attachment's filename is a plain file name")
	case !oneOf(a.MediaType, AttachmentMediaTypes...):
		return errors.New("an attachment's media_type is one of the allowed types")
	case a.SizeBytes < 1 || a.SizeBytes > MaxAttachmentBytes:
		return errors.New("an attachment is 1 byte to 10 MiB")
	case len(a.SHA256) != 64 || strings.Trim(a.SHA256, "0123456789abcdef") != "":
		return errors.New("an attachment's sha256 is 64 lowercase hexadecimal characters")
	}
	return nil
}

// Attachments is the answer of an upload: the files the console keeps, in the order they were sent.
type Attachments struct {
	Attachments []Attachment `json:"attachments"`
}

// validAttachmentIDs checks the attachment IDs of a send.
func validAttachmentIDs(ids []string) error {
	if len(ids) > MaxAttachments {
		return errors.New("a message carries at most 5 attachments")
	}
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		if !ValidULID(id) {
			return errors.New("attachments are the IDs of uploaded files")
		}
		if seen[id] {
			return errors.New("an attachment is named twice")
		}
		seen[id] = true
	}
	return nil
}

// AttachmentSourcePathForHeader omits unsafe or overlong optional source metadata.
// Absolute-path validation remains the receiver's responsibility.
func AttachmentSourcePathForHeader(source string) string {
	if len(source) > MaxAttachmentSourcePathBytes || !utf8.ValidString(source) || strings.ContainsFunc(source, unicode.IsControl) {
		return ""
	}
	return source
}
