package storetest_test

import (
	"context"
	"os"
	"testing"

	"github.com/bkuberek/codeatc/internal/store/storetest"
)

func TestMain(m *testing.M) {
	if os.Getenv("ATC_TEST_STORE_WITHOUT_RUN") == "1" {
		os.Exit(m.Run())
	}
	os.Exit(storetest.Run(m))
}

// Keep these separate: a faster ordinary fixture must not hide the cost or
// coverage of applying migrations to an actually empty database.
func BenchmarkDatabaseSetup(b *testing.B) {
	b.Run("Empty", func(b *testing.B) {
		for b.Loop() {
			s := storetest.OpenUnmigrated(b)
			s.Close()
		}
	})
	b.Run("Migrated", func(b *testing.B) {
		warm := storetest.New(b)
		warm.Close()
		for b.Loop() {
			s := storetest.New(b)
			s.Close()
		}
	})
	b.Run("ApplyMigrations", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			b.StopTimer()
			s := storetest.OpenUnmigrated(b)
			b.StartTimer()
			if err := s.Migrate(context.Background()); err != nil {
				b.Fatal(err)
			}
			b.StopTimer()
			s.Close()
		}
	})
	b.Run("CheckMigrations", func(b *testing.B) {
		s := storetest.New(b)
		for b.Loop() {
			if err := s.Migrate(context.Background()); err != nil {
				b.Fatal(err)
			}
		}
	})
}
