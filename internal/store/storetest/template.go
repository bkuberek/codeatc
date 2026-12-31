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

// latest is the template key of the fully migrated schema; any other key is the version a partial template stops
// before (OpenAt).
const latest = 0

// migrateTemplate brings an empty store to the template's version: every migration, or those before version.
func migrateTemplate(s *store.Store, version int) error {
	if version == latest {
		return s.Migrate(context.Background())
	}
	return s.MigrateBefore(context.Background(), version)
}

// Each snapshot is immutable, with no open pool, WAL, lock or test-owned data. Copying bytes also avoids
// depending on the first test's directory lifetime.
var (
	sqliteMu        sync.Mutex
	sqliteTemplates = map[int]func() ([]byte, error){}
)

func sqliteTemplate(version int) ([]byte, error) {
	sqliteMu.Lock()
	build := sqliteTemplates[version]
	if build == nil {
		build = sync.OnceValues(func() ([]byte, error) { return buildSQLiteTemplate(version) })
		sqliteTemplates[version] = build
	}
	sqliteMu.Unlock()
	return build()
}

func buildSQLiteTemplate(version int) ([]byte, error) {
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
	err = migrateTemplate(s, version)
	// Closing the last connection checkpoints the WAL before reading the file.
	s.Close()
	if err != nil {
		return nil, err
	}
	return os.ReadFile(path)
}

func newSQLite(t testing.TB, version int, opts ...store.Option) *store.Store {
	t.Helper()
	data, err := sqliteTemplate(version)
	if err != nil {
		t.Fatalf("prepare %s SQLite template: %v", templateLabel(version), err)
	}
	path := filepath.Join(t.TempDir(), "atc-tower.db")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("copy %s SQLite template: %v", templateLabel(version), err)
	}
	return openFixture(t, store.SQLiteURL(path), opts...)
}

func templateLabel(version int) string {
	if version == latest {
		return "migrated"
	}
	return fmt.Sprintf("pre-%04d", version)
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

// pgTemplate is one template database on a server, built once.
type pgTemplate struct {
	once sync.Once
	name string
	err  error
}

// template returns the server's template database at version, building it on first use.
func (s *server) template(version int) (string, error) {
	s.templatesMu.Lock()
	if s.templates == nil {
		s.templates = map[int]*pgTemplate{}
	}
	tpl := s.templates[version]
	if tpl == nil {
		tpl = &pgTemplate{}
		s.templates[version] = tpl
	}
	s.templatesMu.Unlock()
	tpl.once.Do(func() { tpl.name, tpl.err = s.buildTemplate(version) })
	return tpl.name, tpl.err
}

func (s *server) buildTemplate(version int) (string, error) {
	name := "lab_test_template_"
	if version != latest {
		name += fmt.Sprintf("v%04d_", version)
	}
	name += strings.ToLower(rand.Text())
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
	err = migrateTemplate(template, version)
	template.Close()
	if err != nil {
		return name, err
	}
	// No test can connect to or mutate the source while databases are cloned.
	return name, s.execAdmin("ALTER DATABASE " + pgx.Identifier{name}.Sanitize() + " ALLOW_CONNECTIONS false")
}

// dropTemplates drops every template database the server built.
func (s *server) dropTemplates() error {
	s.templatesMu.Lock()
	defer s.templatesMu.Unlock()
	var first error
	for _, tpl := range s.templates {
		if tpl.name == "" {
			continue
		}
		if err := s.execAdmin("DROP DATABASE IF EXISTS " + pgx.Identifier{tpl.name}.Sanitize() + " WITH (FORCE)"); err != nil && first == nil {
			first = err
		}
	}
	return first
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
