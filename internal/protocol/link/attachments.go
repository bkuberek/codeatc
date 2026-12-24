package link

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"strings"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// transferTimeout bounds an upload or a download of attachments: up to 5 files of 10 MiB, which take longer than
// the request timeout of the other calls.
const transferTimeout = 5 * time.Minute

// Upload is one file of an upload: the name the console keeps (sanitized there again) and its bytes.
type Upload struct {
	Name       string
	SourcePath string
	Body       io.Reader
}

// UploadAttachments uploads the files of a send before atcd forwards it (worker-protocol.md, "Attachments"): a
// multipart body whose part "from" names the sender, as the send does, followed by one part "file" for each file.
// The console answers what it keeps, which the send then names by ID.
func (c *Client) UploadAttachments(ctx context.Context, epoch int64, from protocol.SendFrom, files []Upload) (protocol.Attachments, error) {
	if err := from.Validate(); err != nil {
		return protocol.Attachments{}, protocol.Invalid("%s", err.Error())
	}
	if len(files) == 0 || len(files) > protocol.MaxAttachments {
		return protocol.Attachments{}, protocol.Invalid("an upload holds 1 to %d files", protocol.MaxAttachments)
	}
	ctx, cancel := context.WithTimeout(ctx, transferTimeout)
	defer cancel()
	body, writer := io.Pipe()
	form := multipart.NewWriter(writer)
	go func() {
		writer.CloseWithError(writeUpload(form, from, files))
	}()
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+c.machinePath("attachments"), body)
	if err != nil {
		_ = body.Close()
		return protocol.Attachments{}, err
	}
	request.Header.Set("Content-Type", form.FormDataContentType())
	c.authorize(request.Header, epoch)
	response, err := c.http.Do(request)
	if err != nil {
		_ = body.Close()
		return protocol.Attachments{}, c.transportError(ctx, err)
	}
	defer response.Body.Close()
	if response.StatusCode >= http.StatusBadRequest {
		return protocol.Attachments{}, readError(response)
	}
	var out protocol.Attachments
	if err := json.NewDecoder(io.LimitReader(response.Body, maxAnswer)).Decode(&out); err != nil {
		return protocol.Attachments{}, fmt.Errorf("the console's answer is not what this route answers: %w", err)
	}
	return out, nil
}

func writeUpload(form *multipart.Writer, from protocol.SendFrom, files []Upload) error {
	raw, err := json.Marshal(from)
	if err != nil {
		return err
	}
	if err := form.WriteField(protocol.FormFrom, string(raw)); err != nil {
		return err
	}
	for _, f := range files {
		header := textproto.MIMEHeader{}
		header.Set("Content-Disposition", mimeDisposition(protocol.FormFile, f.Name))
		header.Set("Content-Type", "application/octet-stream")
		if source := protocol.AttachmentSourcePathForHeader(f.SourcePath); source != "" {
			header.Set("Atc-Source-Path", source)
		}
		part, err := form.CreatePart(header)
		if err != nil {
			return err
		}
		if _, err := io.Copy(part, f.Body); err != nil {
			return err
		}
	}
	return form.Close()
}

// quoteEscaper escapes a name in a form's header as mime/multipart does.
var quoteEscaper = strings.NewReplacer("\\", "\\\\", `"`, "\\\"")

// mimeDisposition is the Content-Disposition of a form's file part.
func mimeDisposition(field, filename string) string {
	return fmt.Sprintf(`form-data; name="%s"; filename="%s"`, quoteEscaper.Replace(field), quoteEscaper.Replace(filename))
}

// DownloadAttachment fetches the file of a message to a session of this machine into w, and refuses an answer
// longer than limit bytes. The caller checks the bytes against the hash the message gave.
func (c *Client) DownloadAttachment(ctx context.Context, epoch int64, id string, w io.Writer, limit int64) error {
	if !protocol.ValidULID(id) {
		return protocol.Invalid("an attachment is named by its ID")
	}
	ctx, cancel := context.WithTimeout(ctx, transferTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+c.machinePath("attachments/"+id), nil)
	if err != nil {
		return err
	}
	c.authorize(request.Header, epoch)
	response, err := c.http.Do(request)
	if err != nil {
		return c.transportError(ctx, err)
	}
	defer response.Body.Close()
	if response.StatusCode >= http.StatusBadRequest {
		return readError(response)
	}
	n, err := io.Copy(w, io.LimitReader(response.Body, limit+1))
	if err != nil {
		return c.transportError(ctx, err)
	}
	if n > limit {
		return fmt.Errorf("the attachment is longer than %d bytes", limit)
	}
	return nil
}
