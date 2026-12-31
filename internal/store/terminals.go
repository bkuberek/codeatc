package store

import (
	"context"
	"errors"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// Terminal is a machine shell, separate from every lane and its generations.
type Terminal struct {
	ID               string  `db:"id" json:"id"`
	MachineID        string  `db:"machine_id" json:"machine_id"`
	Machine          string  `db:"machine" json:"machine"`
	State            string  `db:"state" json:"state"`
	CWD              *string `db:"cwd" json:"cwd"`
	Shell            *string `db:"shell" json:"shell"`
	TmuxTarget       *string `db:"tmux_target" json:"tmux_target"`
	PID              *int    `db:"pid" json:"pid"`
	ProcessStartedAt *int64  `db:"process_started_at" json:"process_started_at"`
	RequestedAt      int64   `db:"requested_at" json:"requested_at"`
	ExpiresAt        int64   `db:"expires_at" json:"expires_at"`
	OpenedAt         *int64  `db:"opened_at" json:"opened_at"`
	CloseRequestedAt *int64  `db:"close_requested_at" json:"close_requested_at"`
	ClosedAt         *int64  `db:"closed_at" json:"closed_at"`
	CloseReason      *string `db:"close_reason" json:"close_reason"`
	Stray            bool    `db:"stray" json:"stray"`
	CreatedAt        int64   `db:"created_at" json:"created_at"`
	UpdatedAt        int64   `db:"updated_at" json:"updated_at"`
}

const terminalSelect = "SELECT t.*, m.name AS machine FROM terminals t JOIN machines m ON t.machine_id=m.id WHERE "

func (q *Queries) GetTerminal(ctx context.Context, id string) (Terminal, error) {
	return queryOne[Terminal](ctx, q.db, terminalSelect+"t.id=$1", id)
}

func (q *Queries) ListTerminals(ctx context.Context, machine string, closed bool) ([]Terminal, error) {
	return queryAll[Terminal](ctx, q.db, terminalSelect+
		"($1='' OR t.machine_id=$1) AND (t.state<>'closed' OR ($2 AND t.closed_at >= $3)) ORDER BY t.requested_at,t.id", machine, closed, q.Now().Add(-7*24*time.Hour).UnixMilli())
}

func (q *Queries) PendingTerminals(ctx context.Context) ([]Terminal, error) {
	return queryAll[Terminal](ctx, q.db, terminalSelect+"t.state='pending'")
}

func (q *Queries) DesiredTerminals(ctx context.Context, machine string, d *protocol.DesiredState) error {
	rows, err := queryAll[Terminal](ctx, q.db, terminalSelect+`t.machine_id=$1 AND (t.state<>'closed' OR t.stray)
 AND ((t.state='pending' AND t.expires_at>$2) OR t.close_requested_at IS NOT NULL OR t.stray) ORDER BY t.requested_at,t.id`, machine, q.nowMs())
	if err != nil {
		return err
	}
	for _, t := range rows {
		if t.State == "pending" {
			item := protocol.TerminalItem{TerminalID: t.ID, RequestedAt: t.RequestedAt, ExpiresAt: t.ExpiresAt}
			if t.CWD != nil {
				item.CWD = *t.CWD
			}
			d.Terminals = append(d.Terminals, item)
		} else {
			at := t.CloseRequestedAt
			if at == nil {
				at = t.ClosedAt
			}
			d.TerminalCloses = append(d.TerminalCloses, protocol.TerminalCloseItem{TerminalID: t.ID, RequestedAt: *at})
		}
	}
	return nil
}

func (q *Queries) terminalChange(ctx context.Context, t Terminal, by Actor, event string, data any) error {
	if err := q.emit(ctx, by, event, Subject{SubjectTerminal, t.ID}, data); err != nil {
		return err
	}
	_, err := q.bumpDesiredRev(ctx, t.MachineID)
	return err
}

// The machine lock serializes admission with other opens, uploads and revocation.
func (q *Queries) OpenTerminal(ctx context.Context, machine, cwd string, by Actor) (Terminal, error) {
	var t Terminal
	err := q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		m, err := q.lockLiveMachine(ctx, machine)
		if errors.Is(err, ErrMachineRevoked) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if !protocol.HasFeature(protocol.ManifestFeatures(m.Manifest), protocol.FeatureTerminals) {
			return protocol.NewError(protocol.CodeTerminalsUnsupported, "the daemon does not support terminals")
		}
		var count int
		if err := q.db.QueryRow(ctx, "SELECT count(*) FROM terminals WHERE machine_id=$1 AND (state<>'closed' OR stray)", machine).Scan(&count); err != nil {
			return err
		}
		if count >= 4 {
			return protocol.NewError(protocol.CodeTooManyTerminals, "this machine already has four terminals")
		}
		if cwd != "" {
			if err := protocol.ValidDirectory(cwd); err != nil {
				return protocol.Invalid("%s", err)
			}
		}
		id, now := q.NewID(), q.Now()
		_, err = q.db.Exec(ctx, `INSERT INTO terminals(id,machine_id,state,cwd,requested_at,expires_at,created_at,updated_at)
 VALUES($1,$2,'pending',$3,$4,$5,$4,$4)`, id, machine, nullString(cwd), now.UnixMilli(), now.Add(2*time.Minute).UnixMilli())
		if err != nil {
			return err
		}
		t, err = q.GetTerminal(ctx, id)
		if err != nil {
			return err
		}
		return q.terminalChange(ctx, t, by, protocol.EventTerminalOpenRequested, protocol.TerminalOpenRequested{TerminalID: id, MachineID: machine, CWD: cwd})
	})
	return t, err
}

func (q *Queries) CloseTerminal(ctx context.Context, id string, by Actor) (Terminal, bool, error) {
	var t Terminal
	var changed bool
	err := q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		row, err := q.GetTerminal(ctx, id)
		if err != nil {
			return err
		}
		if row.State == "closed" || row.CloseRequestedAt != nil {
			t = row
			return nil
		}
		if _, err = q.db.Exec(ctx, "SELECT id FROM machines WHERE id=$1 FOR UPDATE", row.MachineID); err != nil {
			return err
		}
		t, err = q.GetTerminal(ctx, id)
		if err != nil || t.State == "closed" || t.CloseRequestedAt != nil {
			return err
		}
		if t.State == "pending" {
			err = q.finishTerminal(ctx, t, by, protocol.TerminalClosedByOwner)
		} else {
			_, err = q.db.Exec(ctx, "UPDATE terminals SET close_requested_at=$2,updated_at=$2 WHERE id=$1", id, q.nowMs())
			if err == nil {
				err = q.terminalChange(ctx, t, by, protocol.EventTerminalCloseRequested, protocol.TerminalCloseRequested{TerminalID: id})
			}
		}
		if err != nil {
			return err
		}
		changed = true
		t, err = q.GetTerminal(ctx, id)
		return err
	})
	return t, changed, err
}

func (q *Queries) finishTerminal(ctx context.Context, t Terminal, by Actor, reason string) error {
	if _, err := q.exec(ctx, "UPDATE terminals SET state='closed',closed_at=$2,updated_at=$2,close_reason=$3 WHERE id=$1", t.ID, q.nowMs(), reason); err != nil {
		return err
	}
	if reason == protocol.TerminalOpenExpired {
		return q.terminalChange(ctx, t, by, protocol.EventTerminalOpenFailed, protocol.TerminalOpenFailed{TerminalID: t.ID, Code: reason})
	}
	return q.terminalChange(ctx, t, by, protocol.EventTerminalClosed, protocol.TerminalClosed{TerminalID: t.ID, Reason: reason})
}

func (q *Queries) ExpireTerminal(ctx context.Context, t Terminal) (bool, error) {
	var changed bool
	err := q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		lock, err := q.db.Exec(ctx, `SELECT id FROM machines WHERE id=$1 AND EXISTS (
 SELECT 1 FROM terminals WHERE id=$2 AND machine_id=$1 AND state='pending' AND expires_at<=$3) FOR UPDATE`, t.MachineID, t.ID, q.nowMs())
		if err != nil || lock.RowsAffected() == 0 {
			return err
		}
		row, err := q.GetTerminal(ctx, t.ID)
		if err != nil || row.State != "pending" || row.ExpiresAt > q.nowMs() {
			return err
		}
		changed = true
		return q.finishTerminal(ctx, row, SystemActor, protocol.TerminalOpenExpired)
	})
	return changed, err
}

func (q *Queries) revokeTerminals(ctx context.Context, machine string) error {
	rows, err := q.ListTerminals(ctx, machine, false)
	if err != nil {
		return err
	}
	for _, t := range rows {
		if err := q.finishTerminal(ctx, t, SystemActor, protocol.TerminalMachineRevoked); err != nil {
			return err
		}
	}
	return nil
}

// ApplyTerminalFact runs inside the upload transaction with the machine locked.
func (q *Queries) ApplyTerminalFact(ctx context.Context, machine string, fact protocol.TerminalEvent) error {
	t, err := q.GetTerminal(ctx, fact.TerminalRef())
	if err != nil {
		return err
	}
	if t.MachineID != machine {
		return ErrNotFound
	}
	now := q.nowMs()
	switch p := fact.(type) {
	case *protocol.TerminalOpened:
		if t.State == "open" || t.Stray || (t.PID != nil && *t.PID == p.PID && t.ProcessStartedAt != nil && *t.ProcessStartedAt == p.ProcessStartedAt) {
			return nil
		}
		_, err = q.exec(ctx, `UPDATE terminals SET state=CASE WHEN state='closed' THEN 'closed' ELSE 'open' END,
 stray=(state='closed'),pid=$2,process_started_at=$3,tmux_target=$4,shell=$5,cwd=$6,opened_at=$7,updated_at=$7 WHERE id=$1`, t.ID, p.PID, p.ProcessStartedAt, p.TmuxTarget, p.Shell, p.CWD, now)
	case *protocol.TerminalClosed:
		if t.State == "closed" && !t.Stray {
			return nil
		}
		_, err = q.exec(ctx, `UPDATE terminals SET state='closed',stray=false,closed_at=coalesce(closed_at,$2),updated_at=$2,
 close_reason=coalesce(close_reason,$3) WHERE id=$1`, t.ID, now, p.Reason)
	case *protocol.TerminalOpenFailed:
		if t.State == "closed" {
			return nil
		}
		reason := "open_failed"
		if p.Code == protocol.TerminalOpenExpired {
			reason = p.Code
		}
		_, err = q.exec(ctx, "UPDATE terminals SET state='closed',closed_at=$2,updated_at=$2,close_reason=$3 WHERE id=$1", t.ID, now, reason)
	default:
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	_, err = q.bumpDesiredRev(ctx, machine)
	return err
}
