package terminal

import (
	"errors"
	"path/filepath"
	"strings"

	"github.com/bkuberek/codeatc/internal/daemon"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/tmux"
)

// filesTries is how many times the files of a delivery are fetched before it fails, the waits between the tries
// doubling from Timing.FilesRetry: as many as a message's.
const filesTries = 5

func filesKey(deliveryID string) string { return "files:" + deliveryID }

// deliverFiles carries out a file delivery of the owner (terminal.md, "Files from the browser"): it fetches the files
// into uploads/<delivery id>/, types their paths at the pane's prompt without Enter, and reports the outcome once.
// The details of a failure stay in atcd's log; the event names no file and no path.
func (h *Handler) deliverFiles(item protocol.FileDeliveryItem) {
	ctx := h.ctx
	key := filesKey(item.DeliveryID)
	total := int64(0)
	for _, f := range item.Files {
		total += f.SizeBytes
	}
	report := func(eventType string, data any, outcome string) {
		if h.emit(eventType, item.LaneID, item.Generation, data) {
			h.markApplied(key, outcome)
		}
	}
	fail := func(code, detail string, err error) {
		if err != nil {
			h.cfg.Logger.Warn("a file delivery failed", "delivery", item.DeliveryID, "code", code, "error", err)
		}
		report(protocol.EventTerminalFilesFailed, protocol.TerminalFilesFailed{
			DeliveryID: item.DeliveryID, TerminalID: item.TerminalID, Code: code, Detail: detail,
		}, code)
	}
	if h.cfg.Now().UnixMilli() >= item.ExpiresAt {
		fail(protocol.DeliveryExpired, "the delivery waited past its time", nil)
		return
	}
	fetcher, ok := h.host.(daemon.FileFetcher)
	if !ok {
		fail(protocol.DeliveryFetchFailed, "this atcd cannot fetch files", nil)
		return
	}
	root := h.host.Paths().Uploads()
	var files []daemon.LocalFile
	var err error
	wait := h.cfg.Timing.FilesRetry
	for try := 1; ; try++ {
		if files, err = daemon.FetchFiles(ctx, fetcher, root, filepath.Join(root, item.DeliveryID), item.Files); err == nil {
			break
		}
		if ctx.Err() != nil {
			return
		}
		if try == filesTries {
			fail(protocol.DeliveryFetchFailed, "atcd could not fetch the files from the console", err)
			return
		}
		if !h.sleep(ctx, wait) {
			return
		}
		wait *= 2
	}
	paths := make([]string, 0, len(files))
	for _, f := range files {
		paths = append(paths, f.Path)
	}
	term, err := h.paneOf(ctx, protocol.RelayItem{
		Kind: protocol.RelayPane, LaneID: item.LaneID, Generation: item.Generation, TerminalID: item.TerminalID,
		TmuxSocket: item.TmuxSocket, TmuxConsole: item.TmuxConsole, TmuxTarget: item.TmuxTarget,
	})
	if err == nil {
		err = term.typing(ctx, TypedPaths(paths))
	}
	switch {
	case ctx.Err() != nil:
		return
	case errors.Is(err, tmux.ErrNotFound):
		fail(protocol.DeliveryNoPane, "the pane is gone", err)
		return
	case err != nil:
		fail(protocol.DeliveryTypeFailed, "atcd could not type into the pane", err)
		return
	}
	report(protocol.EventTerminalFilesDelivered, protocol.TerminalFilesDelivered{
		DeliveryID: item.DeliveryID, TerminalID: item.TerminalID, FileCount: len(files), TotalBytes: total,
	}, "delivered")
}

// TypedPaths is the text typed for a delivery: the paths separated by spaces and followed by one, each as a shell
// reads it, so that the owner adds a message after them and presses Enter.
func TypedPaths(paths []string) string {
	var b strings.Builder
	for _, p := range paths {
		b.WriteString(QuotePath(p))
		b.WriteByte(' ')
	}
	return b.String()
}

// QuotePath writes a path as it is when it holds only letters, digits and _@%+=:,./-, and otherwise in single quotes
// with each ' written '\”, the way a shell reads it and Claude Code and Codex read a dropped path.
func QuotePath(p string) string {
	if p != "" && strings.IndexFunc(p, func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && !strings.ContainsRune("_@%+=:,./-", r)
	}) < 0 {
		return p
	}
	return "'" + strings.ReplaceAll(p, "'", `'\''`) + "'"
}
