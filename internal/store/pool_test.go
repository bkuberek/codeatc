package store_test

import (
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/store/storetest"
)

// The pool parameters of a Postgres URL set database/sql's limits and never reach the server as settings. The pool
// stays at most store.MaxConns, and an explicit pool_max_conns lowers it.
func TestPoolParametersOfTheURL(t *testing.T) {
	const base = "postgres://u:p@db.example.internal:5432/lab?sslmode=disable"
	cases := []struct {
		name               string
		url                string
		max                int32
		wantOpen           int
		wantLife, wantIdle time.Duration
	}{
		{"none: pgxpool's lifetimes", base, store.MaxConns, 10, time.Hour, 30 * time.Minute},
		{"all four", base + "&pool_max_conns=4&pool_min_conns=2&pool_max_conn_lifetime=90m&pool_max_conn_idle_time=5m",
			store.MaxConns, 4, 90 * time.Minute, 5 * time.Minute},
		{"more than the cap", base + "&pool_max_conns=50", store.MaxConns, 10, time.Hour, 30 * time.Minute},
		{"the option's cap", base, 3, 3, time.Hour, 30 * time.Minute},
	}
	for _, c := range cases {
		open, idle, life, idleTime, runtime, err := store.PoolSettings(c.url, c.max)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if open != c.wantOpen || idle != c.wantOpen || life != c.wantLife || idleTime != c.wantIdle {
			t.Errorf("%s: open %d idle %d lifetime %v idle time %v, want %d %d %v %v",
				c.name, open, idle, life, idleTime, c.wantOpen, c.wantOpen, c.wantLife, c.wantIdle)
		}
		for k := range runtime {
			if strings.HasPrefix(k, "pool_") {
				t.Errorf("%s: %s would reach the server", c.name, k)
			}
		}
	}
	if _, _, _, _, _, err := store.PoolSettings(base+"&pool_max_conns=zero", store.MaxConns); err == nil {
		t.Error("a pool_max_conns that is not a number was accepted")
	}
}

// A store opens on a URL with pool parameters: the server would refuse them as settings.
func TestAStoreOpensWithPoolParameters(t *testing.T) {
	storetest.RequirePostgres(t, "the pool parameters are a Postgres URL's")
	f := newFixture(t)
	sep := "?"
	if strings.Contains(f.DatabaseURL(), "?") {
		sep = "&"
	}
	url := f.DatabaseURL() + sep + "pool_max_conns=2&pool_min_conns=1&pool_max_conn_lifetime=1h&pool_max_conn_idle_time=10m"
	s, err := store.Open(f.ctx, url)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer s.Close()
	if err := s.Ping(f.ctx); err != nil {
		t.Fatalf("ping: %v", err)
	}
	if _, err := s.ListProjects(f.ctx, false); err != nil {
		t.Fatalf("query: %v", err)
	}
}
