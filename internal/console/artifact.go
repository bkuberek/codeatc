package console

import "mime"

// AttachmentPolicy is the content security policy of a file the console serves for showing or downloading: it is
// shown and nothing it holds runs (security.md, "Attachments"). The messaging module's files and the file browser's
// raw files carry it.
const AttachmentPolicy = "default-src 'none'; img-src 'self'; style-src 'unsafe-inline'; sandbox; frame-ancestors 'none'"

// ArtifactPolicy is the policy an HTML artifact runs under (messaging.md, "HTML artifacts"): scripts in a sandbox
// without allow-same-origin, so its origin is opaque, and nothing loaded or sent from anywhere, the console included.
const ArtifactPolicy = "sandbox allow-scripts; default-src 'none'; script-src 'unsafe-inline' 'unsafe-eval' data: blob:; " +
	"style-src 'unsafe-inline' data: blob:; img-src data: blob:; font-src data:; media-src data: blob:; connect-src 'none'; " +
	"frame-src 'none'; worker-src 'none'; form-action 'none'; base-uri 'none'; frame-ancestors 'self'"

// ArtifactPermissions closes the browser's powers to an artifact.
const ArtifactPermissions = "camera=(), microphone=(), geolocation=(), usb=(), serial=(), hid=(), payment=(), clipboard-read=()"

// ArtifactHeaders are the headers of an HTML file served for running, by the attachment artifact route and the file
// browser's (files.md, "HTML artifacts"), but for Cache-Control, which each route sets: one function, so the two
// sandboxes cannot drift apart.
func ArtifactHeaders(filename string) map[string]string {
	return map[string]string{
		"Content-Disposition":          mime.FormatMediaType("inline", map[string]string{"filename": filename}),
		"Content-Security-Policy":      ArtifactPolicy,
		"Cross-Origin-Resource-Policy": "same-origin",
		"Referrer-Policy":              "no-referrer",
		"Permissions-Policy":           ArtifactPermissions,
		"X-Content-Type-Options":       "nosniff",
	}
}

// ViewPolicy is the policy of a PDF or an image that the artifact viewer shows inline (messaging.md, "The artifact
// viewer"): a sandbox without scripts, so the document's origin is opaque and nothing it holds runs, no fetch of any
// kind, and framed only by the console's own page. Chrome draws a PDF under this header but refuses one in an
// <iframe sandbox>, so the UI frames the route without the attribute and the header alone sandboxes the document.
const ViewPolicy = "sandbox; default-src 'none'; img-src 'self'; style-src 'unsafe-inline'; frame-ancestors 'self'"

// ViewHeaders are the headers of a PDF or an image served for showing inline (the attachment view route), but for
// Cache-Control: ArtifactHeaders with ViewPolicy in place of ArtifactPolicy, so the isolation headers cannot drift.
func ViewHeaders(filename string) map[string]string {
	h := ArtifactHeaders(filename)
	h["Content-Security-Policy"] = ViewPolicy
	return h
}
