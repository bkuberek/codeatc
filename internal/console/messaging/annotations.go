package messaging

import (
	"errors"
	"net/http"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

type noteBody struct {
	Anchor string   `json:"anchor"`
	X      *float64 `json:"x,omitempty"`
	Y      *float64 `json:"y,omitempty"`
	Page   *int     `json:"page,omitempty"`
	Line   *int     `json:"line,omitempty"`
	Quote  *string  `json:"quote,omitempty"`
	Text   string   `json:"text"`
}

func (m *Module) getNotes(w http.ResponseWriter, r *http.Request, _ console.Owner) error {
	notes, err := m.st.ListAnnotations(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	protocol.WriteJSON(w, http.StatusOK, map[string]any{"notes": notes})
	return nil
}

func (m *Module) saveNote(w http.ResponseWriter, r *http.Request, _ console.Owner) error {
	var in noteBody
	if err := protocol.DecodeBody(w, r, &in); err != nil {
		return err
	}
	in.Text, _ = Redact(in.Text)
	if in.Quote != nil {
		s, _ := Redact(*in.Quote)
		in.Quote = &s
	}
	n, err := m.st.SaveAnnotation(r.Context(), store.Annotation{ID: r.PathValue("note_id"), AttachmentID: r.PathValue("id"), Anchor: in.Anchor, X: in.X, Y: in.Y, Page: in.Page, Line: in.Line, Quote: in.Quote, Text: in.Text}, m.owner)
	if errors.Is(err, store.ErrInvalid) {
		return protocol.Invalid("%s", err)
	}
	if err != nil {
		return err
	}
	status := http.StatusOK
	if r.Method == http.MethodPost {
		status = http.StatusCreated
	}
	m.hub.Poke()
	protocol.WriteJSON(w, status, map[string]any{"note": n})
	return nil
}

func (m *Module) deleteNote(w http.ResponseWriter, r *http.Request, _ console.Owner) error {
	err := m.st.DeleteAnnotation(r.Context(), r.PathValue("id"), r.PathValue("note_id"), m.owner)
	if errors.Is(err, store.ErrInvalid) {
		return protocol.Invalid("%s", err)
	}
	if err != nil {
		return err
	}
	m.hub.Poke()
	w.WriteHeader(http.StatusNoContent)
	return nil
}
