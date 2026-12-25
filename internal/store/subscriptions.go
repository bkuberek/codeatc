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

// Subscription is a named bucket, containing no provider identity.
type Subscription struct {
	ID        string  `db:"id" json:"id"`
	Provider  string  `db:"provider" json:"provider"`
	Name      string  `db:"name" json:"name"`
	PlanType  *string `db:"plan_type" json:"plan_type"`
	CreatedAt int64   `db:"created_at" json:"created_at"`
}

// SubscriptionSecret returns the console's independent HMAC secret. It is sent only in desired state.
func (q *Queries) SubscriptionSecret(ctx context.Context) (string, error) {
	var secret string
	err := q.db.QueryRow(ctx, `SELECT secret FROM subscription_secrets WHERE id = 1`).Scan(&secret)
	if err == nil {
		if protocol.ValidateSubscription(secret, "") != nil || secret == "" {
			return "", errors.New("store: invalid subscription secret; restore the console backup")
		}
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
		return "", errors.New("store: subscription secret missing; restore the console backup")
	}
	var key [32]byte
	if _, err := rand.Read(key[:]); err != nil {
		return "", err
	}
	secret = hex.EncodeToString(key[:])
	if _, err := q.db.Exec(ctx, `INSERT INTO subscription_secrets(id, secret) VALUES (1,$1) ON CONFLICT(id) DO NOTHING`, secret); err != nil {
		return "", mapErr(err)
	}
	err = q.db.QueryRow(ctx, `SELECT secret FROM subscription_secrets WHERE id = 1`).Scan(&secret)
	return secret, mapErr(err)
}

// ListSubscriptions returns only owner-visible names and plans.
func (q *Queries) ListSubscriptions(ctx context.Context) ([]Subscription, error) {
	return queryAll[Subscription](ctx, q.db, `SELECT id, provider, name, plan_type, created_at FROM subscriptions ORDER BY provider, created_at, id`)
}

// CreateSubscription creates an owner-named bucket for manual assignment.
func (q *Queries) CreateSubscription(ctx context.Context, provider, name string) (Subscription, error) {
	name = strings.TrimSpace(name)
	if !protocol.ValidProvider(provider) || name == "" || utf8.RuneCountInString(name) > 80 || strings.ContainsAny(name, "\r\n\x00") {
		return Subscription{}, invalid("provider and a name of 1 to 80 characters are required")
	}
	s := Subscription{ID: protocol.NewULID(), Provider: provider, Name: name, CreatedAt: q.nowMs()}
	_, err := q.db.Exec(ctx, `INSERT INTO subscriptions(id,provider,name,created_at) VALUES($1,$2,$3,$4)`, s.ID, s.Provider, s.Name, s.CreatedAt)
	return s, mapErr(err)
}

// RenameSubscription changes plain display text only.
func (q *Queries) RenameSubscription(ctx context.Context, id, name string) error {
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > 80 || strings.ContainsAny(name, "\r\n\x00") {
		return invalid("name is 1 to 80 characters")
	}
	tag, err := q.db.Exec(ctx, `UPDATE subscriptions SET name=$2 WHERE id=$1`, id, name)
	if err != nil {
		return mapErr(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (q *Queries) detectedSubscription(ctx context.Context, provider, key, plan string) (*string, error) {
	if err := protocol.ValidateSubscription(key, plan); err != nil {
		return nil, invalid("invalid subscription metadata")
	}
	if key == "" {
		return nil, nil
	}
	var id string
	err := q.db.QueryRow(ctx, `SELECT subscription_id FROM subscription_keys WHERE provider=$1 AND subscription_key=$2`, provider, key).Scan(&id)
	if err != nil && !errors.Is(mapErr(err), ErrNotFound) {
		return nil, mapErr(err)
	}
	if err != nil {
		var n int
		if err := q.db.QueryRow(ctx, `SELECT count(*) FROM subscriptions WHERE provider=$1`, provider).Scan(&n); err != nil {
			return nil, mapErr(err)
		}
		label := "Codex"
		if provider == "claude" {
			label = "Claude"
		}
		name := ""
		for {
			n++
			name = fmt.Sprintf("%s subscription %d", label, n)
			var exists bool
			if err := q.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM subscriptions WHERE provider=$1 AND name=$2)`, provider, name).Scan(&exists); err != nil {
				return nil, mapErr(err)
			}
			if !exists {
				break
			}
		}
		s, err := q.CreateSubscription(ctx, provider, name)
		if err != nil {
			return nil, err
		}
		id = s.ID
		if _, err := q.db.Exec(ctx, `INSERT INTO subscription_keys(provider,subscription_key,subscription_id) VALUES($1,$2,$3)`, provider, key, id); err != nil {
			return nil, mapErr(err)
		}
	}
	if plan != "" {
		if _, err := q.db.Exec(ctx, `UPDATE subscriptions SET plan_type=$2 WHERE id=$1`, id, plan); err != nil {
			return nil, mapErr(err)
		}
	}
	return &id, nil
}

// DetectSubscription records the latest machine login without changing manual overrides.
func (q *Queries) DetectSubscription(ctx context.Context, machine, provider, key, plan string) error {
	return q.atomic(ctx, func(q *Queries) error {
		id, err := q.detectedSubscription(ctx, provider, key, plan)
		if err != nil {
			return err
		}
		_, err = q.db.Exec(ctx, `INSERT INTO machine_subscriptions(machine_id,provider,detected_id) VALUES($1,$2,$3)
   ON CONFLICT(machine_id,provider) DO UPDATE SET detected_id=EXCLUDED.detected_id`, machine, provider, id)
		return mapErr(err)
	})
}

// ResolveSubscription attributes one new row. It never retroactively labels old usage.
func (q *Queries) ResolveSubscription(ctx context.Context, machine, provider, key, plan string) (*string, error) {
	var result *string
	err := q.atomic(ctx, func(q *Queries) error {
		id, err := q.detectedSubscription(ctx, provider, key, plan)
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
	return q.atomic(ctx, func(q *Queries) error {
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

// MachineSubscription is a machine's effective login bucket.
type MachineSubscription struct {
	MachineID      string  `db:"machine_id" json:"machine_id"`
	Provider       string  `db:"provider" json:"provider"`
	SubscriptionID *string `db:"subscription_id" json:"subscription_id"`
	Name           *string `db:"name" json:"name"`
	Manual         bool    `db:"manual" json:"manual"`
}

func (q *Queries) MachineSubscriptions(ctx context.Context) ([]MachineSubscription, error) {
	return queryAll[MachineSubscription](ctx, q.db, `SELECT m.machine_id,m.provider,coalesce(m.override_id,m.detected_id) AS subscription_id,
 s.name, (m.override_id IS NOT NULL) AS manual FROM machine_subscriptions m LEFT JOIN subscriptions s ON s.id=coalesce(m.override_id,m.detected_id)
 ORDER BY m.machine_id,m.provider`)
}

// MergeSubscriptions moves aliases and attributed history together, within one provider.
func (q *Queries) MergeSubscriptions(ctx context.Context, source, target string) error {
	if source == target {
		return invalid("choose a different target")
	}
	return q.atomic(ctx, func(q *Queries) error {
		var matches bool
		if err := q.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM subscriptions a JOIN subscriptions b ON a.provider=b.provider WHERE a.id=$1 AND b.id=$2)`, source, target).Scan(&matches); err != nil {
			return mapErr(err)
		}
		if !matches {
			return invalid("merge needs two subscriptions of the same provider")
		}
		for _, table := range []string{"usage_minute", "session_usage", "provider_windows", "subscription_keys"} {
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
		_, err := q.db.Exec(ctx, `DELETE FROM subscriptions WHERE id=$1`, source)
		return mapErr(err)
	})
}
