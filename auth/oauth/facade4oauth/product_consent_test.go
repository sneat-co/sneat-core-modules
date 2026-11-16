package facade4oauth

import (
	"context"
	"encoding/base64"
	"errors"
	"github.com/sneat-co/sneat-core-modules/auth/oauth/const4oauth"
	"github.com/sneat-co/sneat-core-modules/auth/oauth/dbo4oauth"
	"github.com/sneat-co/sneat-go-core/sneatauth"
	"github.com/stretchr/testify/require"
	"strings"
	"testing"
	"time"
)

func TestOrdinaryProductConsentContextIsOriginalAndScopeBound(t *testing.T) {
	service, _, now := productServiceFixture(t)
	facts := service.verifier.(productBrowserVerifier).verifier.(productFactsVerifier).facts
	ctx, user, cancel, err := service.AuthenticateBrowserContext(context.Background(), "header.payload.signature")
	if err != nil {
		t.Fatal(err)
	}
	defer cancel()
	deadline, ok := ctx.Deadline()
	if !ok || !deadline.Equal(facts.ConsentValidUntil) || user != facts.UID {
		t.Fatal("original consent deadline lost")
	}
	check := func(ctx context.Context, uid, issuer, realm string) error {
		return ValidateProductConsentContext(ctx, uid, issuer, realm, *now)
	}
	if err := check(ctx, user, service.product.issuer, service.product.project); err != nil {
		t.Fatal(err)
	}
	for _, scope := range [][3]string{{"other", service.product.issuer, service.product.project}, {user, "https://other.example/product-delegation/v1", service.product.project}, {user, service.product.issuer, "other-project"}} {
		if check(ctx, scope[0], scope[1], scope[2]) == nil {
			t.Fatal("cross-scope consent accepted")
		}
	}
	forged, stop := context.WithDeadline(context.Background(), deadline)
	defer stop()
	extended, stopExtended := context.WithDeadline(context.WithoutCancel(ctx), deadline.Add(time.Hour))
	defer stopExtended()
	for _, bad := range []context.Context{nil, context.Background(), forged, context.WithoutCancel(ctx), extended} {
		if check(bad, user, service.product.issuer, service.product.project) == nil {
			t.Fatal("missing/forged/extended consent accepted")
		}
	}
	parent, parentCancel := context.WithDeadline(context.Background(), deadline.Add(-time.Second))
	defer parentCancel()
	shorter, _, shortCancel, err := service.AuthenticateBrowserContext(parent, "header.payload.signature")
	if err != nil {
		t.Fatal(err)
	}
	defer shortCancel()
	shortDeadline, _ := shorter.Deadline()
	parentDeadline, _ := parent.Deadline()
	if !shortDeadline.Equal(parentDeadline) {
		t.Fatal("request deadline was extended")
	}
	*now = facts.ConsentValidUntil
	if check(ctx, user, service.product.issuer, service.product.project) == nil {
		t.Fatal("fresh store clock accepted expired proof")
	}
	if _, _, cleanup, err := service.AuthenticateBrowserContext(context.Background(), "header.payload.signature"); err == nil || cleanup != nil {
		t.Fatal("expired proof created a fresh context")
	}
	cancel()
	if !errors.Is(ctx.Err(), context.Canceled) || check(ctx, user, service.product.issuer, service.product.project) == nil {
		t.Fatal("cancelled consent accepted")
	}
}

func TestOrdinaryProductConsentRejectsMissingOrExpandedDeadline(t *testing.T) {
	service, _, now := productServiceFixture(t)
	original := service.verifier.(productBrowserVerifier).verifier.(productFactsVerifier).facts
	for _, kind := range []string{"missing", "expired", "native-expiry", "auth-age"} {
		t.Run(kind, func(t *testing.T) {
			facts := original
			switch kind {
			case "missing":
				facts.ConsentValidUntil = time.Time{}
			case "expired":
				facts.ConsentValidUntil = *now
			case "native-expiry":
				facts.ExpiresAt = now.Add(time.Second)
				facts.ConsentValidUntil = now.Add(time.Minute)
			case "auth-age":
				facts.ConsentValidUntil = facts.AuthTime.Add(5*time.Minute + time.Second)
			}
			verifier := productBrowserVerifier{verifier: productFactsVerifier{facts: facts}, project: service.product.project, now: service.config.Now}
			if _, err := verifier.VerifyIDToken(context.Background(), "header.payload.signature"); !errors.Is(err, ErrInvalidGrant) {
				t.Fatal("unbounded consent admitted", err)
			}
		})
	}
}

func TestOrdinaryConsentRecheckedBetweenVerificationAndContextOrWrite(t *testing.T) {
	for _, phase := range []string{"context", "device-read", "authorize-staging"} {
		t.Run(phase, func(t *testing.T) {
			service, store, now := productServiceFixture(t)
			ctx, _, cancel, err := service.AuthenticateBrowserContext(context.Background(), "header.payload.signature")
			if err != nil {
				t.Fatal(err)
			}
			defer cancel()
			deadline, _ := ctx.Deadline()
			switch phase {
			case "context":
				// The original verifier returns valid facts, but consent expires before
				// the context owner can hand them to a consumer.
				calls := 0
				before := *now
				service.config.Now = func() time.Time {
					calls++
					if calls >= 2 {
						return deadline
					}
					return before
				}
				service.verifier = productBrowserVerifier{verifier: service.verifier.(productBrowserVerifier).verifier, project: service.product.project, now: service.config.Now}
				if _, _, cleanup, err := service.AuthenticateBrowserContext(context.Background(), "header.payload.signature"); err == nil || cleanup != nil {
					t.Fatal("proof expired during context construction")
				}
			case "device-read":
				store.getDeviceAuthByUserCode = func(context.Context, string) (string, dbo4oauth.DeviceAuthorization, error) {
					*now = deadline
					return "id", dbo4oauth.DeviceAuthorization{CredentialFamily: sneatauth.ProductDelegationFamily, CredentialIssuer: service.product.issuer, FirebaseProject: service.product.project}, nil
				}
				if service.DecideDevice(ctx, "code", "uid", true) == nil {
					t.Fatal("proof expired during source read was accepted")
				}
			case "authorize-staging":
				calls := 0
				before := *now
				service.config.Now = func() time.Time {
					calls++
					if calls >= 2 {
						return deadline
					}
					return before
				}
				_, err := service.Authorize(ctx, "uid", AuthorizeRequest{ClientID: "datatug-web", RedirectURI: "https://datatug.app/auth/callback", State: "fixture", CodeChallenge: strings.Repeat("a", 43), CodeChallengeMethod: "S256"})
				if err == nil {
					t.Fatal("proof expired during code staging was accepted")
				}
			}
		})
	}
}

func TestLegacyBrowserContextRetainsExistingProtocol(t *testing.T) {
	verifier := &mockVerifier{verifyFunc: func(context.Context, string) (VerifiedIdentity, error) {
		return VerifiedIdentity{UserID: "legacy-user"}, nil
	}}
	service, err := NewService(&mockStore{}, &mockIssuer{}, verifier, validConfig())
	if err != nil {
		t.Fatal(err)
	}
	original := context.Background()
	ctx, uid, cancel, err := service.AuthenticateBrowserContext(original, "legacy-firebase")
	if err != nil || ctx != original || uid != "legacy-user" || cancel == nil {
		t.Fatal("legacy browser behavior changed", err)
	}
	cancel()
	if err := service.DecideDevice(original, "code", " ", true); !errors.Is(err, ErrInvalidGrant) {
		t.Fatal("legacy blank UID accepted", err)
	}
	if _, err := service.Authorize(original, " ", AuthorizeRequest{}); !errors.Is(err, ErrInvalidGrant) {
		t.Fatal("legacy blank authorization UID accepted", err)
	}
}

func TestOrdinaryProductRefusesDecisionAndAuthorizeWithoutConsentContext(t *testing.T) {
	service, store, _ := productServiceFixture(t)
	store.putAuthCodeFunc = func(context.Context, string, dbo4oauth.AuthorizationCode) error {
		t.Fatal("code stored without browser consent context")
		return nil
	}
	store.decideDeviceAuthFunc = func(context.Context, string, string, bool, time.Time) error {
		t.Fatal("decision stored without browser consent context")
		return nil
	}
	err := service.DecideDevice(context.Background(), "ABCD-EFGH", "uid", true)
	require.ErrorIs(t, err, ErrInvalidGrant)
	web := service.config.Clients[const4oauth.ClientIDDataTugWeb]
	_, err = service.Authorize(context.Background(), "uid", AuthorizeRequest{
		ClientID: web.ID, RedirectURI: web.RedirectURIs[0], State: "state", CodeChallengeMethod: "S256",
		CodeChallenge: base64.RawURLEncoding.EncodeToString(make([]byte, 32)),
	})
	require.ErrorIs(t, err, ErrInvalidGrant)
}
