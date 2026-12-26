package messaging

import "github.com/bkuberek/codeatc/internal/redact"

// Redact replaces what looks like a credential with a placeholder naming its kind, and says whether it replaced
// anything (redact.Text).
func Redact(body string) (string, bool) { return redact.Text(body) }
