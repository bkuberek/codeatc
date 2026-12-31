package notifications

import (
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"testing"

	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/store/storetest"
)

func TestRegisteringExistingDevicePreservesPolicy(t *testing.T) {
	for _, primary := range []bool{true, false} {
		name := "fanout opt-out"
		if primary {
			name = "primary"
		}
		t.Run(name, func(t *testing.T) {
			st := storetest.New(t)
			m, request := reviewConsole(t, st, t.TempDir())
			key, err := ecdh.P256().GenerateKey(rand.Reader)
			must(t, err)
			keys := map[string]string{"p256dh": base64.RawURLEncoding.EncodeToString(key.PublicKey().Bytes()), "auth": base64.RawURLEncoding.EncodeToString(make([]byte, 16))}
			input := map[string]any{"label": "Example device", "subscription": map[string]any{
				"endpoint": "https://fcm.googleapis.com/fcm/send/example", "keys": keys,
			}}
			register := func() store.NotificationDestination {
				t.Helper()
				status, raw := request("POST", "/v1/notifications/devices", input)
				if status != 201 {
					t.Fatalf("registration status=%d", status)
				}
				var d store.NotificationDestination
				must(t, json.Unmarshal(raw, &d))
				return d
			}
			d := register()
			if !d.Enabled || !d.Primary || d.Fanout || d.Private || !d.Link {
				t.Fatal("new device did not receive registration defaults")
			}
			status, _ := request("PUT", "/v1/notifications/destinations/"+d.ID, destinationInput{
				Label: d.Label, Provider: d.Provider, Enabled: false, Primary: primary, Private: true, Link: false, Fanout: false,
			})
			if status != 200 {
				t.Fatalf("policy edit status=%d", status)
			}
			input["label"] = "Renamed device"
			key, err = ecdh.P256().GenerateKey(rand.Reader)
			must(t, err)
			keys["p256dh"] = base64.RawURLEncoding.EncodeToString(key.PublicKey().Bytes())
			keys["auth"] = base64.RawURLEncoding.EncodeToString([]byte("example-auth-key"))
			for range 2 {
				again := register()
				if again.ID != d.ID || !again.Private || again.Link || again.Primary != primary || again.Fanout || !again.Enabled || again.Label != "Renamed device" {
					t.Fatalf("re-registration changed policy or failed to update device: id_match=%t private=%t link=%t primary=%t fanout=%t enabled=%t label=%q", again.ID == d.ID, again.Private, again.Link, again.Primary, again.Fanout, again.Enabled, again.Label)
				}
			}
			ds, err := st.NotificationDestinations(t.Context())
			must(t, err)
			if len(ds) != 1 || !ds[0].Private || ds[0].Link || ds[0].Fanout || ds[0].Primary != primary || !ds[0].Enabled {
				t.Fatal("saved policy changed or duplicate device created")
			}
			c, err := m.decrypt(ds[0])
			must(t, err)
			if c.Subscription == nil || c.Subscription.Keys.P256dh != keys["p256dh"] || c.Subscription.Keys.Auth != keys["auth"] {
				t.Fatal("subscription keys were not refreshed")
			}
		})
	}
}
