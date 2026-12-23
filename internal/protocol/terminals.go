package protocol

import "errors"

type TerminalItem struct {
	TerminalID  string `json:"terminal_id"`
	CWD         string `json:"cwd"`
	RequestedAt int64  `json:"requested_at"`
	ExpiresAt   int64  `json:"expires_at"`
}

func (t TerminalItem) Validate() error {
	if !ValidULID(t.TerminalID) || t.RequestedAt < 1 || t.ExpiresAt <= t.RequestedAt {
		return errors.New("invalid terminal id or opening window")
	}
	if t.CWD != "" {
		return ValidDirectory(t.CWD)
	}
	return nil
}

type TerminalCloseItem struct {
	TerminalID  string `json:"terminal_id"`
	RequestedAt int64  `json:"requested_at"`
}

func (t TerminalCloseItem) Validate() error {
	if !ValidULID(t.TerminalID) || t.RequestedAt < 1 {
		return errors.New("invalid terminal close")
	}
	return nil
}

func validRelayTarget(lane string, generation int, terminal string) bool {
	if terminal != "" {
		return ValidULID(terminal) && lane == "" && generation == 0
	}
	return ValidULID(lane) && generation > 0
}
