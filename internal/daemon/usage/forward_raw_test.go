package usage

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/otel"
	"github.com/bkuberek/codeatc/internal/protocol"
)

func TestForwardingWithoutLabelsPassesEveryRecordOnUnchanged(t *testing.T) {
	external := newCollectorServer(t, http.StatusOK)
	r := newRig(t, func(o *Options) { o.ForwardEndpoint = external.URL })
	r.sessions.set(claudeRow(claudeSID, laneA, 2, protocol.StateWorking))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go r.c.forwarder.run(ctx)

	r.mustPost(otel.Metrics, metricsBody(claudeResource(),
		metricSpec{Name: otel.MetricClaudeTokenUsage, Value: 7, At: r.at(0), Attrs: claudeAttrs(map[string]any{"type": "input"})},
		metricSpec{Name: "some_other_tool.requests", Value: 3, At: r.at(0), Attrs: map[string]any{"kind": "x"}},
	))
	waitFor(t, "the forward", func() bool { return len(external.got("/v1/metrics")) == 1 })
	body := external.got("/v1/metrics")[0]
	for _, want := range []string{otel.MetricClaudeTokenUsage, "some_other_tool.requests"} {
		if !strings.Contains(body, want) {
			t.Errorf("the forward lacks %s: %s", want, body)
		}
	}
	for _, label := range []string{"ropeshift.project", "ropeshift.lane.id", "lab.provider", "lab.kind"} {
		if strings.Contains(body, `"`+label+`"`) {
			t.Errorf("the forward carries the label %s without ForwardLabels: %s", label, body)
		}
	}
}
