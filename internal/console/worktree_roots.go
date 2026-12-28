package console

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

func (c *Console) putWorktreeRoot(w http.ResponseWriter, r *http.Request, owner Owner) error {
	var body struct {
		Root json.RawMessage `json:"worktree_root"`
	}
	if err := protocol.DecodeBody(w, r, &body); err != nil {
		return err
	}
	if len(body.Root) == 0 {
		return protocol.Invalid("worktree_root is required")
	}
	var root *string
	if !bytes.Equal(bytes.TrimSpace(body.Root), []byte("null")) {
		var value string
		if json.Unmarshal(body.Root, &value) != nil || protocol.ValidateWorktreeRoot(value) != nil {
			return protocol.Invalid("worktree_root is a clean absolute or home-relative directory")
		}
		root = &value
	}
	m, err := c.st.SetWorktreeRoot(r.Context(), r.PathValue("id"), root, owner.Login)
	switch {
	case errors.Is(err, store.ErrInvalid):
		// The store names the root and the rule it breaks on the machine.
		return protocol.Invalid("%s", invalidDetail(err))
	case err != nil:
		return err
	}
	effective, err := c.st.MachineWorktreeRoot(r.Context(), m)
	if err != nil {
		return err
	}
	c.hub.Poke()
	protocol.WriteJSON(w, http.StatusOK, map[string]any{"id": m.ID, "worktree_root": m.WorktreeRoot, "effective_worktree_root": effective})
	return nil
}
