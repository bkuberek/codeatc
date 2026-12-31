package store

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// Subscription is a named bucket. Name is its display name (subscriptionDisplayName); Email is the signed-in
// account's email as last detected.
type Subscription struct {
	ID         string  `db:"id" json:"id"`
	Provider   string  `db:"provider" json:"provider"`
	Name       string  `db:"name" json:"name"`
	PlanType   *string `db:"plan_type" json:"plan_type"`
	Email      *string `db:"email" json:"email"`
	OwnerNamed bool    `db:"owner_named" json:"owner_named"`
	CreatedAt  int64   `db:"created_at" json:"created_at"`
}

// subscriptionDisplayName is the name a subscription shows everywhere (metrics.md, "Subscription names"): the
// owner's name when the owner set one, else the account's email, else the generated name. It reads the row as s.
const subscriptionDisplayName = `CASE WHEN s.owner_named THEN s.name ELSE coalesce(s.email, s.name) END`

// SubscriptionSecret returns the console's independent HMAC secret. It is sent only in desired state.
func (q *Queries) SubscriptionSecret(ctx context.Context) (string, error) {
	secret, err := q.readSubscriptionSecret(ctx)
	if err == nil {
		return secret, nil
	}
	if !errors.Is(mapErr(err), ErrNotFound) {
		return "", fmt.Errorf("store: read subscription secret: %w", mapErr(err))
	}
	var hasKeys bool
	if err := q.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM subscription_keys)`).Scan(&hasKeys); err != nil {
		return "", mapErr(err)
	}
	if hasKeys {
		// A first-key transaction may have committed its secret after our initial read.
		secret, err = q.readSubscriptionSecret(ctx)
		if errors.Is(mapErr(err), ErrNotFound) {
			return "", errors.New("store: subscription secret missing; restore the console backup")
		}
		return secret, err
	}
	var key [32]byte
	if _, err := rand.Read(key[:]); err != nil {
		return "", err
	}
	secret = hex.EncodeToString(key[:])
	if _, err := q.exec(ctx, `INSERT INTO subscription_secrets(id, secret) VALUES (1,$1) ON CONFLICT(id) DO NOTHING`, secret); err != nil {
		return "", mapErr(err)
	}
	return q.readSubscriptionSecret(ctx)
}

func (q *Queries) readSubscriptionSecret(ctx context.Context) (string, error) {
	var secret string
	if err := q.db.QueryRow(ctx, `SELECT secret FROM subscription_secrets WHERE id = 1`).Scan(&secret); err != nil {
		return "", mapErr(err)
	}
	if protocol.ValidateSubscription(secret, "") != nil || secret == "" {
		return "", errors.New("store: invalid subscription secret; restore the console backup")
	}
	return secret, nil
}

// ListSubscriptions returns the display names, plans and emails of the subscriptions, and whether the owner named
// each one.
func (q *Queries) ListSubscriptions(ctx context.Context) ([]Subscription, error) {
	return queryAll[Subscription](ctx, q.db, `SELECT s.id, s.provider, `+subscriptionDisplayName+` AS name, s.plan_type, s.email, s.owner_named, s.created_at
 FROM subscriptions s ORDER BY s.provider, s.created_at, s.id`)
}

// CreateSubscription creates an owner-named bucket for manual assignment.
func (q *Queries) CreateSubscription(ctx context.Context, provider, name string) (Subscription, error) {
	return q.createSubscription(ctx, provider, name, true)
}

func (q *Queries) createSubscription(ctx context.Context, provider, name string, ownerNamed bool) (Subscription, error) {
	name = strings.TrimSpace(name)
	if !protocol.ValidProvider(provider) || name == "" || utf8.RuneCountInString(name) > 80 || strings.ContainsAny(name, "\r\n\x00") {
		return Subscription{}, invalid("provider and a name of 1 to 80 characters are required")
	}
	s := Subscription{ID: protocol.NewULID(), Provider: provider, Name: name, OwnerNamed: ownerNamed, CreatedAt: q.nowMs()}
	_, err := q.exec(ctx, `INSERT INTO subscriptions(id,provider,name,owner_named,created_at) VALUES($1,$2,$3,$4,$5)`, s.ID, s.Provider, s.Name, s.OwnerNamed, s.CreatedAt)
	return s, mapErr(err)
}

// RenameSubscription sets the owner's name for a subscription, plain display text only. It wins over the email.
// An empty name (after trimming) clears the owner's name: the subscription shows its email again, or a generated
// name when it has none.
func (q *Queries) RenameSubscription(ctx context.Context, id, name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return q.clearSubscriptionName(ctx, id)
	}
	if utf8.RuneCountInString(name) > 80 || strings.ContainsAny(name, "\r\n\x00") {
		return invalid("name is at most 80 characters on one line")
	}
	tag, err := q.exec(ctx, `UPDATE subscriptions SET name=$2, owner_named=TRUE WHERE id=$1`, id, name)
	if err != nil {
		return mapErr(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// clearSubscriptionName gives a subscription back to detection: its name is generated again, as for a new
// detection, and its email shows when it has one. A subscription the owner has not named stays as it is.
func (q *Queries) clearSubscriptionName(ctx context.Context, id string) error {
	return q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		var provider string
		var ownerNamed bool
		if err := q.db.QueryRow(ctx, `SELECT provider, owner_named FROM subscriptions WHERE id=$1`, id).Scan(&provider, &ownerNamed); err != nil {
			return mapErr(err)
		}
		if !ownerNamed {
			return nil
		}
		name, err := q.generatedSubscriptionName(ctx, provider, id)
		if err != nil {
			return err
		}
		_, err = q.db.Exec(ctx, `UPDATE subscriptions SET name=$2, owner_named=FALSE WHERE id=$1`, id, name)
		return mapErr(err)
	})
}

// generatedSubscriptionName returns the first "Claude subscription N" or "Codex subscription N" that no other
// subscription of the provider has, counting from the number of the others. except is the subscription that is
// being named, or "" for a new one.
func (q *Queries) generatedSubscriptionName(ctx context.Context, provider, except string) (string, error) {
	var n int
	if err := q.db.QueryRow(ctx, `SELECT count(*) FROM subscriptions WHERE provider=$1 AND id<>$2`, provider, except).Scan(&n); err != nil {
		return "", mapErr(err)
	}
	label := "Codex"
	if provider == "claude" {
		label = "Claude"
	}
	for {
		n++
		name := fmt.Sprintf("%s subscription %d", label, n)
		var exists bool
		if err := q.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM subscriptions WHERE provider=$1 AND name=$2 AND id<>$3)`, provider, name, except).Scan(&exists); err != nil {
			return "", mapErr(err)
		}
		if !exists {
			return name, nil
		}
	}
}

func (q *Queries) detectedSubscription(ctx context.Context, provider, key, plan, email string, observedAt int64) (*string, error) {
	if err := protocol.ValidateSubscription(key, plan); err != nil {
		return nil, invalid("invalid subscription metadata")
	}
	if email != "" && (key == "" || !protocol.ValidSubscriptionEmail(email)) {
		return nil, invalid("invalid subscription metadata")
	}
	if key == "" {
		return nil, nil
	}
	// Uploads need not follow a desired-state read. Keep the secret and the first key
	// in the same transaction so an early report cannot block all later desired state.
	if _, err := q.SubscriptionSecret(ctx); err != nil {
		return nil, err
	}
	var id string
	err := q.db.QueryRow(ctx, `SELECT subscription_id FROM subscription_keys WHERE provider=$1 AND subscription_key=$2`, provider, key).Scan(&id)
	if err != nil && !errors.Is(mapErr(err), ErrNotFound) {
		return nil, mapErr(err)
	}
	if err != nil {
		name, err := q.generatedSubscriptionName(ctx, provider, "")
		if err != nil {
			return nil, err
		}
		s, err := q.createSubscription(ctx, provider, name, false)
		if err != nil {
			return nil, err
		}
		id = s.ID
		if _, err := q.exec(ctx, `INSERT INTO subscription_keys(provider,subscription_key,subscription_id) VALUES($1,$2,$3)`, provider, key, id); err != nil {
			return nil, mapErr(err)
		}
	}
	if plan != "" {
		// An event time has no upper bound, so a machine whose clock runs ahead would pin the plan until real time
		// caught up: the observation never counts as later than the store's own clock.
		if now := q.nowMs(); observedAt > now {
			observedAt = now
		}
		// The plan belongs to the account, not to the machine that reported it: a report replaces it only when it
		// is not older than the stored observation, so an offline machine's backlog never rewinds it.
		if _, err := q.exec(ctx, `UPDATE subscriptions SET plan_type=$2, plan_observed_at=$3
   WHERE id=$1 AND (plan_observed_at IS NULL OR plan_observed_at <= $3)`, id, plan, observedAt); err != nil {
			return nil, mapErr(err)
		}
	}
	// The newest email of a fingerprint replaces the stored one; no email never clears it.
	if email != "" {
		if _, err := q.exec(ctx, `UPDATE subscriptions SET email=$2 WHERE id=$1`, id, email); err != nil {
			return nil, mapErr(err)
		}
	}
	return &id, nil
}

// DetectSubscription is DetectSubscriptionAt observed now.
func (q *Queries) DetectSubscription(ctx context.Context, machine, provider, key, plan, email string) error {
	return q.DetectSubscriptionAt(ctx, machine, provider, key, plan, email, q.nowMs())
}

// DetectSubscriptionAt records the latest machine login, with the email of its account when the machine reported
// one, without changing manual overrides.
// The plan it carries counts as observed at observedAt (epoch ms, the event's occurred_at, capped at the store's now).
func (q *Queries) DetectSubscriptionAt(ctx context.Context, machine, provider, key, plan, email string, observedAt int64) error {
	return q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		id, err := q.detectedSubscription(ctx, provider, key, plan, email, observedAt)
		if err != nil {
			return err
		}
		_, err = q.db.Exec(ctx, `INSERT INTO machine_subscriptions(machine_id,provider,detected_id) VALUES($1,$2,$3)
   ON CONFLICT(machine_id,provider) DO UPDATE SET detected_id=EXCLUDED.detected_id`, machine, provider, id)
		return mapErr(err)
	})
}

// ResolveSubscription is ResolveSubscriptionAt observed now.
func (q *Queries) ResolveSubscription(ctx context.Context, machine, provider, key, plan string) (*string, error) {
	return q.ResolveSubscriptionAt(ctx, machine, provider, key, plan, q.nowMs())
}

// ResolveSubscriptionAt attributes one new row. It never retroactively labels old usage, and it never changes a
// stored email.
// The plan it carries counts as observed at observedAt (epoch ms, the event's occurred_at, capped at the store's now).
func (q *Queries) ResolveSubscriptionAt(ctx context.Context, machine, provider, key, plan string, observedAt int64) (*string, error) {
	var result *string
	err := q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		id, err := q.detectedSubscription(ctx, provider, key, plan, "", observedAt)
		if err != nil {
			return err
		}
		result = id
		var override *string
		err = q.db.QueryRow(ctx, `SELECT override_id FROM machine_subscriptions WHERE machine_id=$1 AND provider=$2`, machine, provider).Scan(&override)
		if err != nil && !errors.Is(mapErr(err), ErrNotFound) {
			return mapErr(err)
		}
		if override != nil {
			result = override
		}
		return nil
	})
	return result, err
}

// AssignSubscription sets or clears a manual override of a machine/provider.
func (q *Queries) AssignSubscription(ctx context.Context, machine, provider, id string) error {
	if !protocol.ValidProvider(provider) {
		return invalid("unknown provider")
	}
	return q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		if id != "" {
			var matches bool
			if err := q.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM subscriptions WHERE id=$1 AND provider=$2)`, id, provider).Scan(&matches); err != nil {
				return mapErr(err)
			}
			if !matches {
				return invalid("subscription provider does not match")
			}
		}
		_, err := q.db.Exec(ctx, `INSERT INTO machine_subscriptions(machine_id,provider,override_id) VALUES($1,$2,$3)
   ON CONFLICT(machine_id,provider) DO UPDATE SET override_id=EXCLUDED.override_id`, machine, provider, nullString(id))
		return mapErr(err)
	})
}

// MachineSubscription is a machine's effective login bucket. Name is the subscription's display name.
type MachineSubscription struct {
	MachineID      string  `db:"machine_id" json:"machine_id"`
	Provider       string  `db:"provider" json:"provider"`
	SubscriptionID *string `db:"subscription_id" json:"subscription_id"`
	Name           *string `db:"name" json:"name"`
	Manual         bool    `db:"manual" json:"manual"`
}

func (q *Queries) MachineSubscriptions(ctx context.Context) ([]MachineSubscription, error) {
	return queryAll[MachineSubscription](ctx, q.db, `SELECT m.machine_id,m.provider,coalesce(m.override_id,m.detected_id) AS subscription_id,
 `+subscriptionDisplayName+` AS name, (m.override_id IS NOT NULL) AS manual FROM machine_subscriptions m LEFT JOIN subscriptions s ON s.id=coalesce(m.override_id,m.detected_id)
 ORDER BY m.machine_id,m.provider`)
}

// MergeSubscriptions moves aliases and attributed history together, within one provider.
func (q *Queries) MergeSubscriptions(ctx context.Context, source, target string) error {
	if source == target {
		return invalid("choose a different target")
	}
	return q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		var matches bool
		if err := q.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM subscriptions a JOIN subscriptions b ON a.provider=b.provider WHERE a.id=$1 AND b.id=$2)`, source, target).Scan(&matches); err != nil {
			return mapErr(err)
		}
		if !matches {
			return invalid("merge needs two subscriptions of the same provider")
		}
		for _, table := range []string{"usage_slot", "usage_minute", "session_usage", "provider_windows", "subscription_keys"} {
			if _, err := q.db.Exec(ctx, `UPDATE `+table+` SET subscription_id=$2 WHERE subscription_id=$1`, source, target); err != nil {
				return mapErr(err)
			}
		}
		// Combine daily rows first: a source and target can share a lane/day after login changes.
		if _, err := q.db.Exec(ctx, `INSERT INTO usage_subscription_daily(machine_id,provider,day,subscription_id,project_id,lane_id,from_ms,to_ms,tokens,cost_usd)
   SELECT machine_id,provider,day,$2,project_id,lane_id,from_ms,to_ms,tokens,cost_usd FROM usage_subscription_daily WHERE subscription_id=$1
   ON CONFLICT(machine_id,provider,day,subscription_id,project_id,lane_id) DO UPDATE SET tokens=usage_subscription_daily.tokens+EXCLUDED.tokens,
   cost_usd=CASE WHEN usage_subscription_daily.cost_usd IS NULL AND EXCLUDED.cost_usd IS NULL THEN NULL ELSE coalesce(usage_subscription_daily.cost_usd,0)+coalesce(EXCLUDED.cost_usd,0) END`, source, target); err != nil {
			return mapErr(err)
		}
		if _, err := q.db.Exec(ctx, `DELETE FROM usage_subscription_daily WHERE subscription_id=$1`, source); err != nil {
			return mapErr(err)
		}
		for _, col := range []string{"detected_id", "override_id"} {
			if _, err := q.db.Exec(ctx, `UPDATE machine_subscriptions SET `+col+`=$2 WHERE `+col+`=$1`, source, target); err != nil {
				return mapErr(err)
			}
		}
		// The target takes the source's email when it has none; it keeps its own name.
		if _, err := q.db.Exec(ctx, `UPDATE subscriptions SET email=(SELECT email FROM subscriptions WHERE id=$1) WHERE id=$2 AND email IS NULL`, source, target); err != nil {
			return mapErr(err)
		}
		_, err := q.db.Exec(ctx, `DELETE FROM subscriptions WHERE id=$1`, source)
		return mapErr(err)
	})
}
