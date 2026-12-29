package discovery

import (
	"log/slog"
	"testing"

	"github.com/bkuberek/codeatc/internal/discovery/merge"
	"github.com/bkuberek/codeatc/internal/protocol"
)

func TestManagedDiscoveryDoesNotResolveProject(t *testing.T) {
	project := protocol.NewULID()
	for _, kind := range []string{protocol.KindManaged, protocol.KindObserved} {
		t.Run(kind, func(t *testing.T) {
			calls := 0
			e := &Engine{log: slog.Default(), cfg: Config{Project: func(string) string { calls++; return project }}}
			row := e.buildRow(&record{kind: kind}, merge.Session{Provider: protocol.ProviderClaude, CWD: "/home/user/example"})
			if kind == protocol.KindManaged {
				if row.ProjectID != "" || calls != 0 {
					t.Fatalf("managed project=%q calls=%d", row.ProjectID, calls)
				}
			} else if row.ProjectID != project || calls != 1 {
				t.Fatalf("observed project=%q calls=%d", row.ProjectID, calls)
			}
		})
	}
}
