package delivery

import (
	"fmt"
	"strings"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// Wrap is the text a recipient sees (messaging.md, "What the recipient sees"). The first line says who sent the
// message and what to do with it, so an agent can tell a peer message from the owner and answer with the ID of
// the message; the body follows untouched. The ID in the first line is also how the delivery finds out that the
// recipient started a turn on the message (see Admits).
//
//	[atc message 01JF4… from coordinator:ropeshift (Codex on ms) · kind instruction · thread 01JF3…]
//	Reply with: atc send --reply 01JF4… "<text>"  (or the atc_send tool with reply_to)
//
//	<body>
//
// A message with files ends with a line for each, after a blank line, which names where atcd keeps it on this
// machine, so that Claude Code and Codex open it by its path:
//
//	Attachment: /home/user/.local/state/atcd/attachments/01JF4…/screenshot.png (image/png, 245.3 KiB)
func Wrap(m protocol.MessageItem, files ...LocalFile) string {
	thread := m.ThreadID
	if thread == "" {
		thread = m.ID
	}
	var b strings.Builder
	fmt.Fprintf(&b, "[atc message %s from %s · kind %s · thread %s]\n", m.ID, senderText(m.From, m.Schedule), m.Kind, thread)
	fmt.Fprintf(&b, "Reply with: atc send --reply %s \"<text>\"  (or the atc_send tool with reply_to)\n\n", m.ID)
	b.WriteString(m.Body)
	for i, f := range files {
		if i == 0 {
			b.WriteString("\n")
		}
		fmt.Fprintf(&b, "\nAttachment: %s (%s, %s)", f.Path, f.MediaType, humanSize(f.SizeBytes))
	}
	return b.String()
}

// senderText is "<address> (<Provider> on <machine>)" for a session, and the owner or the console otherwise. A
// message a schedule sent is the owner's and names the schedule: "owner (schedule nightly-review)"
// (schedules.md, "What a recipient sees").
func senderText(from protocol.MessageSender, schedule string) string {
	switch from.Kind {
	case protocol.FromOwner:
		if schedule != "" {
			return "owner (schedule " + schedule + ")"
		}
		return "owner"
	case protocol.FromSystem:
		return "the console"
	}
	address := from.Address
	if address == "" {
		address = protocol.AddressLane + from.ID
	}
	var where []string
	if name := providerName(from.Provider); name != "" {
		where = append(where, name)
	}
	if from.Machine != "" {
		where = append(where, "on "+from.Machine)
	}
	if len(where) == 0 {
		return address
	}
	return address + " (" + strings.Join(where, " ") + ")"
}

// providerName is how a provider is written for a reader.
func providerName(provider string) string {
	switch provider {
	case protocol.ProviderClaude:
		return "Claude Code"
	case protocol.ProviderCodex:
		return "Codex"
	}
	return provider
}
