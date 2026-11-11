package dal4oauth

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/auth/oauth/dbo4oauth"
	"github.com/sneat-co/sneat-core-modules/auth/oauth/facade4oauth"
	"github.com/sneat-co/sneat-go-core/firestorepolicy"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
)

// Exercise actual deployment placement rules, never a test-specific allowlist.
func protectedStoreDB(t *testing.T) dal.DB {
	t.Helper()
	db, e := firestorepolicy.ProtectRootCollections(sneatcoretesting.NewMemoryDB())
	if e != nil {
		t.Fatal(e)
	}
	return db
}

func TestAuthorizationCodeUsesAuthInfrastructureAndRemainsSingleUse(t *testing.T) {
	db := protectedStoreDB(t)
	store, e := NewStore(db)
	if e != nil {
		t.Fatal(e)
	}
	ctx := context.Background()
	now := time.Now().UTC().Truncate(dal.TimePrecision)
	code := dbo4oauth.AuthorizationCode{ClientID: "web-client", Audience: "aud", Product: "datatug", UserID: "user", RedirectURI: "https://app.test/cb", Scopes: []string{"openid"}, CodeChallenge: "challenge", CreatedAt: now, ExpiresAt: now.Add(time.Minute)}
	if e := store.PutAuthorizationCode(ctx, "opaque-code", code); e != nil {
		t.Fatal(e)
	}
	target := record.NewKeyWithParentAndID(record.NewKeyWithID("ext", "auth"), "oauthAuthorizationCodes", "opaque-code")
	var stored dbo4oauth.AuthorizationCode
	if e := db.Get(ctx, record.NewRecordWithData(target, &stored)); e != nil {
		t.Fatal(e)
	}
	if stored.ExpiresAt != code.ExpiresAt || stored.CodeChallenge != code.CodeChallenge {
		t.Fatal("binding or expiry changed")
	}
	if e := db.Get(ctx, record.NewRecord(record.NewKeyWithID("oauthAuthorizationCodes", "opaque-code"))); !record.IsNotFound(e) {
		t.Fatal("obsolete root used", e)
	}
	if e := store.ConsumeAuthorizationCode(ctx, "opaque-code", now); e != nil {
		t.Fatal(e)
	}
	if e := store.ConsumeAuthorizationCode(ctx, "opaque-code", now); !errors.Is(e, facade4oauth.ErrInvalidGrant) {
		t.Fatal("replay accepted", e)
	}
	if e := store.IsGrantActive(ctx, "web:opaque-code", "user", now); e != nil {
		t.Fatal(e)
	}
	if e := store.RevokeGrant(ctx, "web:opaque-code", "user", now); e != nil {
		t.Fatal(e)
	}
	if e := store.IsGrantActive(ctx, "web:opaque-code", "user", now); !errors.Is(e, facade4oauth.ErrRevoked) {
		t.Fatal(e)
	}
}

func TestDeviceStateUsesAuthNamespaceWithoutLegacyFallback(t *testing.T) {
	raw := sneatcoretesting.NewMemoryDB()
	ctx := context.Background()
	now := time.Now().UTC()
	authorization := dbo4oauth.DeviceAuthorization{ClientID: "sneat-cli", Audience: "sneat-cli", Product: "sneat", Scopes: []string{"openid"}, Status: dbo4oauth.StatusApproved, UserID: "old-user", CreatedAt: now, ExpiresAt: now.Add(10 * time.Minute), PollIntervalSeconds: 5}
	ref := dbo4oauth.UserCodeRef{AuthorizationID: "device", ExpiresAt: authorization.ExpiresAt}
	if err := raw.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		if err := tx.Set(ctx, newRecord(record.NewKeyWithID("oauthDeviceAuthorizations", "device"), &authorization)); err != nil {
			return err
		}
		return tx.Set(ctx, newRecord(record.NewKeyWithID("oauthDeviceUserCodes", "code"), &ref))
	}); err != nil {
		t.Fatal(err)
	}
	db, err := firestorepolicy.ProtectRootCollections(raw)
	if err != nil {
		t.Fatal(err)
	}
	store, err := NewStore(db)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.GetDeviceAuthorizationByUserCode(ctx, "code"); !errors.Is(err, facade4oauth.ErrNotFound) {
		t.Fatalf("old user code resolved: %v", err)
	}
	if _, _, err := store.PrepareDeviceExchange(ctx, "device", "sneat-cli", now); !errors.Is(err, facade4oauth.ErrNotFound) {
		t.Fatalf("old approved grant prepared: %v", err)
	}
	if err := store.ConsumeDeviceAuthorization(ctx, "device", "sneat-cli", now); !errors.Is(err, facade4oauth.ErrNotFound) {
		t.Fatalf("old approved grant consumed: %v", err)
	}
	if err := store.IsGrantActive(ctx, "device", "old-user", now); !errors.Is(err, facade4oauth.ErrRevoked) {
		t.Fatalf("old grant active: %v", err)
	}
	// Fresh state may reuse opaque IDs without reading or modifying retained roots.
	authorization.Status = dbo4oauth.StatusPending
	authorization.UserID = ""
	if err := store.CreateDeviceAuthorization(ctx, "device", "code", authorization, ref); err != nil {
		t.Fatal(err)
	}
	for want, key := range map[string]*record.Key{"ext/auth/deviceAuthorizations/device": deviceKey("device"), "ext/auth/deviceUserCodes/code": userCodeKey("code")} {
		if key.String() != want {
			t.Fatalf("key=%s want=%s", key, want)
		}
		if exists, err := raw.Exists(ctx, key); err != nil || !exists {
			t.Fatalf("fresh path absent: %v %v", exists, err)
		}
	}
	if err := store.DecideDeviceAuthorization(ctx, "device", "new-user", true, now); err != nil {
		t.Fatal(err)
	}
	if _, outcome, err := store.PrepareDeviceExchange(ctx, "device", "wrong-client", now); err != nil || outcome != facade4oauth.DeviceExchangeInvalid {
		t.Fatalf("client binding changed: %v %v", outcome, err)
	}
	if err := store.ConsumeDeviceAuthorization(ctx, "device", "wrong-client", now); !errors.Is(err, facade4oauth.ErrInvalidGrant) {
		t.Fatal(err)
	}
	if err := store.ConsumeDeviceAuthorization(ctx, "device", "sneat-cli", now); err != nil {
		t.Fatal(err)
	}
	if err := store.ConsumeDeviceAuthorization(ctx, "device", "sneat-cli", now); !errors.Is(err, facade4oauth.ErrInvalidGrant) {
		t.Fatal("one-time use lost", err)
	}
	if err := store.IsGrantActive(ctx, "device", "old-user", now); !errors.Is(err, facade4oauth.ErrRevoked) {
		t.Fatal("owner binding lost", err)
	}
	if err := store.IsGrantActive(ctx, "device", "new-user", now); err != nil {
		t.Fatal(err)
	}
	var old dbo4oauth.DeviceAuthorization
	if err := raw.Get(ctx, newRecord(record.NewKeyWithID("oauthDeviceAuthorizations", "device"), &old)); err != nil || old.UserID != "old-user" || old.Status != dbo4oauth.StatusApproved {
		t.Fatalf("retained record mutated: %+v %v", old, err)
	}
}
