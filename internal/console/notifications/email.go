package notifications

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"html"
	"mime/multipart"
	"mime/quotedprintable"
	"net"
	"net/http"
	"net/mail"
	"net/smtp"
	"net/textproto"
	"net/url"
	"strings"
	"time"
)

func singleMailbox(value string) bool {
	address, err := mail.ParseAddress(value)
	return err == nil && address.Address == value && !strings.ContainsAny(value, "\r\n\x00")
}

func emailMessage(c credentials, p envelope) ([]byte, error) {
	var alternatives bytes.Buffer
	writer := multipart.NewWriter(&alternatives)
	text := p.Body
	if p.URL != "" {
		text += "\n" + p.URL
	}
	for _, part := range []struct{ kind, body string }{
		{"text/plain", text},
		{"text/html", "<p>" + strings.ReplaceAll(html.EscapeString(text), "\n", "<br>") + "</p>"},
	} {
		header := textproto.MIMEHeader{"Content-Type": {part.kind + "; charset=utf-8"}, "Content-Transfer-Encoding": {"quoted-printable"}}
		out, err := writer.CreatePart(header)
		if err != nil {
			return nil, err
		}
		encoded := quotedprintable.NewWriter(out)
		if _, err = encoded.Write([]byte(part.body)); err != nil {
			return nil, err
		}
		if err = encoded.Close(); err != nil {
			return nil, err
		}
	}
	if err := writer.Close(); err != nil {
		return nil, err
	}
	id := url.PathEscape(p.ID)
	headers := fmt.Sprintf("From: %s\r\nTo: %s\r\nSubject: CodeATC notification\r\nDate: %s\r\nMessage-ID: <%s@codeatc.invalid>\r\nMIME-Version: 1.0\r\nContent-Type: multipart/alternative; boundary=%q\r\n\r\n", c.From, c.To, time.UnixMilli(p.OccurredAt).UTC().Format(time.RFC1123Z), id, writer.Boundary())
	message := append([]byte(headers), alternatives.Bytes()...)
	if len(message) > 65536 {
		return nil, errors.New("request_limit")
	}
	return message, nil
}

var errSMTPResponseLimit = errors.New("SMTP response limit")

// Bound SMTP replies, and allow a separate bounded TLS handshake budget.
type smtpResponseConn struct {
	net.Conn
	remaining int
}

func (c *smtpResponseConn) Read(p []byte) (int, error) {
	if c.remaining <= 0 {
		return 0, errSMTPResponseLimit
	}
	if len(p) > c.remaining {
		p = p[:c.remaining]
	}
	n, err := c.Conn.Read(p)
	c.remaining -= n
	return n, err
}

func smtpResult(err error) sendResult {
	if err == nil {
		return sendResult{}
	}
	if errors.Is(err, errSMTPResponseLimit) {
		return sendResult{Code: "response_limit", Transient: true}
	}
	var reply *textproto.Error
	if errors.As(err, &reply) {
		return sendResult{Code: "smtp_rejected", Transient: reply.Code >= 400 && reply.Code < 500}
	}
	return sendResult{Code: "transport_error", Transient: true}
}

func sendEmail(ctx context.Context, c credentials, p envelope, u *url.URL, private bool) sendResult {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	message, err := emailMessage(c, p)
	if err != nil {
		return sendResult{Code: "request_limit"}
	}
	client := destinationClient(u, private)
	defer client.CloseIdleConnections()
	port := u.Port()
	if port == "" {
		port = "587"
	}
	conn, err := client.Transport.(*http.Transport).DialContext(ctx, "tcp", net.JoinHostPort(u.Hostname(), port))
	if err != nil {
		return smtpResult(err)
	}
	defer func() { _ = conn.Close() }()
	deadline, _ := ctx.Deadline()
	if err = conn.SetDeadline(deadline); err != nil {
		return smtpResult(err)
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	return smtpExchange(conn, u.Hostname(), c, message, &tls.Config{ServerName: u.Hostname(), MinVersion: tls.VersionTLS12})
}

func smtpExchange(conn net.Conn, host string, c credentials, message []byte, config *tls.Config) sendResult {
	bounded := &smtpResponseConn{Conn: conn, remaining: 8192}
	relay, err := smtp.NewClient(bounded, host)
	if err != nil {
		return smtpResult(err)
	}
	defer func() { _ = relay.Close() }()
	if err = relay.Hello("localhost"); err != nil {
		return smtpResult(err)
	}
	if ok, _ := relay.Extension("STARTTLS"); !ok {
		return sendResult{Code: "starttls_required"}
	}
	bounded.remaining = 256 * 1024
	if err = relay.StartTLS(config); err != nil {
		var verification *tls.CertificateVerificationError
		if errors.As(err, &verification) {
			return sendResult{Code: "tls_failed"}
		}
		return smtpResult(err)
	}
	bounded.remaining = 8192
	_, mechanisms := relay.Extension("AUTH")
	if !strings.Contains(" "+strings.ToUpper(mechanisms)+" ", " PLAIN ") {
		return sendResult{Code: "smtp_auth_unavailable"}
	}
	if err = relay.Auth(smtp.PlainAuth("", c.Username, c.Password, host)); err != nil {
		return smtpResult(err)
	}
	if err = relay.Mail(c.From); err != nil {
		return smtpResult(err)
	}
	if err = relay.Rcpt(c.To); err != nil {
		return smtpResult(err)
	}
	out, err := relay.Data()
	if err != nil {
		return smtpResult(err)
	}
	if _, err = out.Write(message); err != nil {
		return smtpResult(err)
	}
	if err = out.Close(); err != nil {
		return smtpResult(err)
	}
	_ = relay.Quit()
	return sendResult{}
}
