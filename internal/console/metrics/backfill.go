package metrics

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// postBackfill takes the daily rows of one ccusage run from a machine's atcd and upserts them into usage_daily
// with the source ccusage, keyed by machine, provider, day, model and source (metrics.md, "Backfill with ccusage").
// The rows are the machine's own: the machine is the one the credential names, never one the body says. A rerun
// is safe, because each row replaces the row with its key; the request is one transaction, so a failure leaves
// none of it.
func (m *Module) postBackfill(st *store.Store, log *slog.Logger) console.MachineHandler {
	return func(w http.ResponseWriter, r *http.Request, machine store.Machine) error {
		var req protocol.UsageBackfill
		if err := protocol.DecodeBody(w, r, &req); err != nil {
			return err
		}
		if err := req.Validate(); err != nil {
			return protocol.Invalid("%s", err)
		}
		version := req.CcusageVersion
		err := st.InTx(r.Context(), func(ctx context.Context, tx *store.Tx) error {
			for _, row := range req.Daily {
				if err := tx.UpsertUsageDaily(ctx, store.UsageDaily{
					MachineID: machine.ID, Provider: row.Provider, Day: row.Day, Model: row.Model, Source: store.SourceCcusage,
					InputTokens: row.InputTokens, OutputTokens: row.OutputTokens, CacheReadTokens: row.CacheReadTokens,
					CacheCreationTokens: row.CacheCreationTokens, CostEstimateUSD: row.CostEstimateUSD, CcusageVersion: &version,
				}); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
		log.Info("ccusage backfill stored", "machine", machine.Name, "rows", len(req.Daily), "ccusage", version)
		protocol.WriteJSON(w, http.StatusOK, protocol.UsageBackfillReply{Written: len(req.Daily)})
		return nil
	}
}
