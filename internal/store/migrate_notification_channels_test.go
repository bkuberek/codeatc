package store_test

import (
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/store/storetest"
)

func TestNotificationChannelMigrationPreservesDeliveryState(t *testing.T) {
	s := storetest.OpenUnmigrated(t)
	migrations, err := store.EmbeddedMigrations()
	if strings.HasPrefix(s.DatabaseURL(), "sqlite:") {
		migrations, err = store.EmbeddedSQLiteMigrations()
	}
	if err != nil {
		t.Fatal(err)
	}
	split := -1
	for i, m := range migrations {
		if strings.HasSuffix(m.Name(), "notification_channels") {
			split = i
			break
		}
	}
	if split < 0 {
		t.Fatal("notification channel migration missing")
	}
	if err = s.MigrateWith(t.Context(), migrations[:split]); err != nil {
		t.Fatal(err)
	}
	for _, sql := range []string{
		`INSERT INTO notification_destinations (id,label,provider,secret,created_at,updated_at,is_primary,last_sent_at,last_test_at) VALUES ('alpha','Example device','webpush','example-ciphertext',1,2,true,3,4)`,
		`INSERT INTO notification_devices (id,label,created_at) VALUES ('alpha','Example device',1)`,
		`INSERT INTO notification_jobs (id,destination_id,kind,source_id,transition,created_at,due_at,attempts,batch_id,payload) VALUES ('beta','alpha','message','example','created',1,2,3,'example-batch','example-payload')`,
	} {
		if err = s.RawExec(t.Context(), sql); err != nil {
			t.Fatal(err)
		}
	}
	if err = s.Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	d, err := s.NotificationDestination(t.Context(), "alpha")
	if err != nil || d.Secret != "example-ciphertext" || !d.Primary || d.LastSentAt != 3 || d.LastTestAt != 4 {
		t.Fatalf("destination state lost: %v", err)
	}
	jobs, err := s.PreparedNotificationJobs(t.Context())
	if err != nil || len(jobs) != 1 || jobs[0].Payload != "example-payload" || jobs[0].Attempts != 3 {
		t.Fatalf("job state lost: %v", err)
	}
	for _, provider := range []string{"pushover", "gotify", "matrix", "email"} {
		if err = s.SaveNotificationDestination(t.Context(), store.NotificationDestination{ID: provider, Label: "Example destination", Provider: provider, Secret: "example-ciphertext"}, false, store.OwnerActor("owner@example.com")); err != nil {
			t.Fatal(err)
		}
	}
	if err = s.RawExec(t.Context(), `UPDATE notification_destinations SET provider='invalid' WHERE id='alpha'`); err == nil {
		t.Fatal("provider constraint lost")
	}
	// Rebuild must retain the original device FK and cascading deletion of queued work.
	if err = s.RawExec(t.Context(), `INSERT INTO notification_devices (id,label,created_at) VALUES ('missing','Example',1)`); err == nil {
		t.Fatal("device foreign key lost")
	}
	if err = s.DeleteNotificationDestination(t.Context(), "alpha", store.OwnerActor("owner@example.com")); err != nil {
		t.Fatal(err)
	}
	jobs, err = s.PreparedNotificationJobs(t.Context())
	if err != nil || len(jobs) != 0 {
		t.Fatal("cascade no longer deletes jobs")
	}
}
