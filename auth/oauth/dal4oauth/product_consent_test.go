package dal4oauth

import (
	"context"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/auth/oauth/dbo4oauth"
	"testing"
)

func TestOrdinaryConsentStoreRequiresExactLoadedSourceBinding(t *testing.T) {
	for _, kind := range []string{"legacy", "issuer", "realm"} {
		t.Run(kind, func(t *testing.T) {
			store, db, _, auth, _ := productStoreFixture(t)
			auth.Status = dbo4oauth.StatusPending
			auth.UserID = ""
			auth.DecidedAt = nil
			switch kind {
			case "legacy":
				auth.CredentialFamily = ""
				auth.CredentialIssuer = ""
				auth.FirebaseProject = ""
			case "issuer":
				auth.CredentialIssuer = "https://other.example/product-delegation/v1"
			case "realm":
				auth.FirebaseProject = "other-project"
			}
			seedProductDevice(t, store, auth)
			if store.DecideDeviceAuthorization(productConsentContext(t, store), "device", "uid", true, store.now()) == nil {
				t.Fatal("ordinary consent crossed loaded source scope")
			}
			value := new(dbo4oauth.DeviceAuthorization)
			if err := db.Get(context.Background(), record.NewRecordWithData(deviceKey("device"), value)); err != nil || value.Status != dbo4oauth.StatusPending {
				t.Fatal("refused source was changed", err)
			}
		})
	}
}
