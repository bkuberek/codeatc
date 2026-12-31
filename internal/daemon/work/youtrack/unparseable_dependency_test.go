package youtrack

import (
	"net/http"
	"testing"
)

func TestUnparseableOpenDependencyKeepsItemNotReady(t *testing.T) {
	for _, blocker := range []string{"OTHER_TEAM-4", "PLATFORMCORE-9"} {
		t.Run(blocker, func(t *testing.T) {
			body := `[{"idReadable":"PRJ-1","summary":"Example","project":{"shortName":"PRJ"},
			  "customFields":[{"name":"State","value":{"name":"Open","isResolved":false}}],
			  "links":[{"direction":"INWARD","linkType":{"sourceToTarget":"is required for","targetToSource":"depends on","directed":true},
			    "issues":[{"idReadable":"` + blocker + `","resolved":null}]}]}]`
			r := newTestReader(t, func(req *http.Request) (*http.Response, error) {
				if req.URL.Query().Get("$skip") == "0" {
					return response(200, body), nil
				}
				return response(200, "[]"), nil
			})
			frame, err := r.Snapshot(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			item := frame.Items[0]
			if item.Ready {
				t.Fatalf("PRJ-1 depends on unresolved %s but ready=%t", blocker, item.Ready)
			}
			if len(item.Unresolved) != 1 || item.Unresolved[0] != blocker {
				t.Fatalf("unresolved = %v, want [%s]", item.Unresolved, blocker)
			}
		})
	}
}

func TestUnparseableResolvedDependencyIsIgnored(t *testing.T) {
	body := `[{"idReadable":"PRJ-1","summary":"Example","project":{"shortName":"PRJ"},
	  "customFields":[{"name":"State","value":{"name":"Open","isResolved":false}}],
	  "links":[{"direction":"INWARD","linkType":{"sourceToTarget":"is required for","targetToSource":"depends on","directed":true},
	    "issues":[{"idReadable":"OTHER_TEAM-4","resolved":1700000000000}]}]}]`
	r := newTestReader(t, func(req *http.Request) (*http.Response, error) {
		if req.URL.Query().Get("$skip") == "0" {
			return response(200, body), nil
		}
		return response(200, "[]"), nil
	})
	frame, err := r.Snapshot(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if item := frame.Items[0]; !item.Ready || len(item.Unresolved) != 0 {
		t.Fatalf("ready=%t unresolved=%v", item.Ready, item.Unresolved)
	}
}
