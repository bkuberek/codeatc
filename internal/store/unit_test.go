package store_test

import (
	"errors"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/store"
)

func TestNewULID(t *testing.T) {
	re := regexp.MustCompile(`^[0-9A-HJKMNP-TV-Z]{26}$`)
	seen := map[string]bool{}
	for i := 0; i < 1000; i++ {
		id := store.NewULID(t0)
		if !re.MatchString(id) {
			t.Fatalf("ULID %q is not 26 Crockford base32 characters", id)
		}
		if seen[id] {
			t.Fatalf("ULID %q repeated", id)
		}
		seen[id] = true
	}
	earlier, later := store.NewULID(t0), store.NewULID(t0.Add(time.Millisecond))
	if earlier[:10] >= later[:10] {
		t.Fatalf("ULID time prefixes %q and %q do not sort by time", earlier[:10], later[:10])
	}
	if got := store.NewULID(time.UnixMilli(0))[:10]; got != "0000000000" {
		t.Fatalf("time prefix of the epoch = %q", got)
	}
}

func TestMergeCounters(t *testing.T) {
	tests := []struct {
		name, a, b, want string
	}{
		{"adds numbers", `{"x":1,"y":2}`, `{"x":4}`, `{"x":5,"y":2}`},
		{"adds nested objects", `{"calls":{"Edit":1}}`, `{"calls":{"Edit":2,"Bash":1}}`, `{"calls":{"Bash":1,"Edit":3}}`},
		{"new keys", `{}`, `{"z":3}`, `{"z":3}`},
		{"empty stored", ``, `{"z":3}`, `{"z":3}`},
		{"non-numbers are replaced", `{"s":"a","n":1}`, `{"s":"b","n":"x"}`, `{"n":"x","s":"b"}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := store.MergeCounters([]byte(tt.a), []byte(tt.b))
			if err != nil || string(got) != tt.want {
				t.Fatalf("MergeCounters = %s, %v, want %s", got, err, tt.want)
			}
		})
	}
	if _, err := store.MergeCounters([]byte(`[1]`), []byte(`{}`)); err == nil {
		t.Fatal("a non-object detail merged")
	}
}

func TestDefaultCheckoutPath(t *testing.T) {
	tests := []struct {
		url, want string
		bad       bool
	}{
		{"git@github.com:example/lab-console.git", "development/example/lab-console", false},
		{"https://github.com/example/lab-console", "development/example/lab-console", false},
		{"https://github.com/example/lab-console.git/", "development/example/lab-console", false},
		{"ssh://git@github.com/example/configuration.git", "development/example/configuration", false},
		{"https://git.example.com/group/sub/repo.git", "development/sub/repo", false},
		{"atc-tower", "", true},
		{"https://github.com/", "", true},
		{"", "", true},
	}
	for _, tt := range tests {
		got, err := store.DefaultCheckoutPath(tt.url)
		if tt.bad {
			if !errors.Is(err, store.ErrInvalid) {
				t.Errorf("%q: err = %v, want ErrInvalid", tt.url, err)
			}
			continue
		}
		if err != nil || got != tt.want {
			t.Errorf("%q = %q, %v, want %q", tt.url, got, err, tt.want)
		}
	}
}

func TestValidMachineName(t *testing.T) {
	for name, want := range map[string]bool{
		"alpha": true, "gamma": true, "beta": true, "a-b": true, strings.Repeat("a", 32): true,
		"": false, "3m": false, "Xs": false, "a_b": false, strings.Repeat("a", 33): false,
	} {
		if got := store.ValidMachineName(name); got != want {
			t.Errorf("ValidMachineName(%q) = %v, want %v", name, got, want)
		}
	}
}

func TestOpenDoesNotLeakThePasswordOfABadURL(t *testing.T) {
	_, err := store.Open(t.Context(), "postgres://user:hunter2@host:notaport/db")
	if err == nil {
		t.Fatal("Open accepted a bad URL")
	}
	if strings.Contains(err.Error(), "hunter2") {
		t.Fatalf("error leaks the password: %v", err)
	}
}
