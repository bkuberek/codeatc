package protocol

import (
	"net/url"
	"strconv"
)

// PatternAttach is the browser's route to a session's terminal (terminal.md, "Attach relay"), upgraded to a
// WebSocket with the subprotocol SubprotocolAttach. The console's checks before it upgrades answer with the
// codes CodeSessionRequired, CodeForbidden, CodeLaneEnded, CodeNoPane, CodeMachineUnreachable,
// CodeObservedConfirmationRequired and CodeTooManyRelays.
const PatternAttach = "GET /v1/sessions/{lane_id}/attach"

// ConfirmObserved is the value of the confirm parameter that lets an interactive attach reach an observed session.
const ConfirmObserved = "observed"

// AttachParams are the query parameters of an attach: `cols=<n>&rows=<n>&read_only=<0|1>[&confirm=observed]`.
type AttachParams struct {
	Cols, Rows int
	ReadOnly   bool
	// Confirmed is the owner's word that an interactive attach to an observed session is meant.
	Confirmed bool
}

// ParseAttachParams reads the query of an attach request. Anything missing or malformed is a 400 invalid.
func ParseAttachParams(query url.Values) (AttachParams, error) {
	var p AttachParams
	var err error
	if p.Cols, err = strconv.Atoi(query.Get("cols")); err != nil {
		return AttachParams{}, Invalid("cols is a whole number from %d to %d", MinTerminalDim, MaxTerminalDim)
	}
	if p.Rows, err = strconv.Atoi(query.Get("rows")); err != nil {
		return AttachParams{}, Invalid("rows is a whole number from %d to %d", MinTerminalDim, MaxTerminalDim)
	}
	if err := ValidateTerminalSize(p.Cols, p.Rows); err != nil {
		return AttachParams{}, Invalid("%s", err.Error())
	}
	switch query.Get("read_only") {
	case "0":
	case "1":
		p.ReadOnly = true
	default:
		return AttachParams{}, Invalid("read_only is 0 or 1")
	}
	switch query.Get("confirm") {
	case "":
	case ConfirmObserved:
		p.Confirmed = true
	default:
		return AttachParams{}, Invalid("confirm is %s when it is given", ConfirmObserved)
	}
	return p, nil
}

// Query renders the parameters as a query string.
func (p AttachParams) Query() string {
	read := "0"
	if p.ReadOnly {
		read = "1"
	}
	values := url.Values{"cols": {strconv.Itoa(p.Cols)}, "rows": {strconv.Itoa(p.Rows)}, "read_only": {read}}
	if p.Confirmed {
		values.Set("confirm", ConfirmObserved)
	}
	return values.Encode()
}

// NeedsConfirmation says whether the console must refuse this attach with 403 observed_confirmation_required: an
// interactive attach to an observed session that carries no confirmation.
func (p AttachParams) NeedsConfirmation(sessionKind string) bool {
	return sessionKind == KindObserved && !p.ReadOnly && !p.Confirmed
}
