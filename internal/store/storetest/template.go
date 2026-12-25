package storetest

import (
	"context"
	"crypto/rand"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/bkuberek/codeatc/internal/store"
)

// The snapshot is immutable, with no open pool, WAL, lock or test-owned data.
// Copying bytes also avoids depending on the first test's directory lifetime.
var sqliteTemplate = sync.OnceValues(buildSQLiteTemplate)

func buildSQLiteTemplate() ([]byte, error) {
	dir, err := os.MkdirTemp("", "atc-test-schema-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "template.db")
	s, err := store.Open(context.Background(), store.SQLiteURL(path))
	if err != nil {
		return nil, err
	}
	err = s.Migrate(context.Background())
	// Closing the last connection checkpoints the WAL before reading the file.
	s.Close()
	if err != nil {
		return nil, err
	}
	return os.ReadFile(path)
}

func newSQLite(t testing.TB, opts ...store.Option) *store.Store {
	t.Helper()
	data, err := sqliteTemplate()
	if err != nil {
		t.Fatalf("prepare migrated SQLite template: %v", err)
	}
	path := filepath.Join(t.TempDir(), "atc-tower.db")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("copy migrated SQLite template: %v", err)
	}
	return openFixture(t, store.SQLiteURL(path), opts...)
}

func openFixture(t testing.TB, raw string, opts ...store.Option) *store.Store {
	t.Helper()
	s, err := store.Open(context.Background(), raw, opts...)
	if err != nil {
		t.Fatalf("open migrated fixture: %v", err)
	}
	t.Cleanup(s.Close)
	// Keep fake-clock migration metadata local to this fixture as before.
	if err := s.RawExec(context.Background(), "UPDATE schema_migrations SET applied_at = $1", s.Now().UnixMilli()); err != nil {
		t.Fatalf("set fixture migration clock: %v", err)
	}
	return s
}

func (s *server) buildTemplate() (string, error) {
	name := "lab_test_template_" + strings.ToLower(rand.Text())
	if err := s.execAdmin("CREATE DATABASE " + pgx.Identifier{name}.Sanitize()); err != nil {
		return "", err
	}
	u, err := url.Parse(s.adminURL)
	if err != nil {
		return name, fmt.Errorf("parse test database URL")
	}
	u.Path = "/" + name
	template, err := store.Open(context.Background(), u.String(), store.WithMaxConns(testMaxConns))
	if err != nil {
		return name, err
	}
	err = template.Migrate(context.Background())
	template.Close()
	if err != nil {
		return name, err
	}
	// No test can connect to or mutate the source while databases are cloned.
	return name, s.execAdmin("ALTER DATABASE " + pgx.Identifier{name}.Sanitize() + " ALLOW_CONNECTIONS false")
}

func (s *server) dropTemplate() error {
	if s.templateName == "" {
		return nil
	}
	return s.execAdmin("DROP DATABASE IF EXISTS " + pgx.Identifier{s.templateName}.Sanitize() + " WITH (FORCE)")
}

func (s *server) execAdmin(query string) error {
	ctx, cancel := context.WithTimeout(context.Background(), startTimeout)
	defer cancel()
	admin, err := pgx.Connect(ctx, s.adminURL)
	if err != nil {
		return fmt.Errorf("connect to test database server")
	}
	defer admin.Close(ctx)
	_, err = admin.Exec(ctx, query)
	return err
}
