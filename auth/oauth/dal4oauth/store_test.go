// Copyright 2026 Sneat.app

package dal4oauth

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/sneat-co/sneat-core-modules/auth/oauth/dbo4oauth"
	"github.com/sneat-co/sneat-core-modules/auth/oauth/facade4oauth"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
)

func TestStoreDeviceAuthorizationIsAtomicAndSingleUse(t *testing.T) {
	ctx := context.Background()
	store, err := NewStore(sneatcoretesting.NewMemoryDB())
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, time.September, 19, 12, 0, 0, 0, time.UTC)
	authorization := dbo4oauth.DeviceAuthorization{
		ClientID: "sneat-cli", Audience: "sneat-cli", Product: "sneat", Scopes: []string{"openid"}, Status: dbo4oauth.StatusPending,
		CreatedAt: now, ExpiresAt: now.Add(10 * time.Minute), PollIntervalSeconds: 5,
	}
	ref := dbo4oauth.UserCodeRef{AuthorizationID: "device-hash", ExpiresAt: authorization.ExpiresAt}
	if err = store.CreateDeviceAuthorization(ctx, "device-hash", "user-hash", authorization, ref); err != nil {
		t.Fatal(err)
	}
	if err = store.CreateDeviceAuthorization(ctx, "device-other", "user-hash", authorization, dbo4oauth.UserCodeRef{AuthorizationID: "device-other", ExpiresAt: authorization.ExpiresAt}); !errors.Is(err, facade4oauth.ErrConflict) {
		t.Fatalf("duplicate user lookup = %v", err)
	}
	if err = store.DecideDeviceAuthorization(ctx, "device-hash", "uid", true, now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	loaded, outcome, err := store.PrepareDeviceExchange(ctx, "device-hash", "sneat-cli", now.Add(2*time.Second))
	if err != nil || outcome != facade4oauth.DeviceExchangeReady || loaded.UserID != "uid" {
		t.Fatalf("prepare = %+v, %q, %v", loaded, outcome, err)
	}
	if err = store.ConsumeDeviceAuthorization(ctx, "device-hash", "sneat-cli", now.Add(2*time.Second)); err != nil {
		t.Fatal(err)
	}
	if err = store.ConsumeDeviceAuthorization(ctx, "device-hash", "sneat-cli", now.Add(3*time.Second)); !errors.Is(err, facade4oauth.ErrInvalidGrant) {
		t.Fatalf("reused authorization = %v", err)
	}
}
