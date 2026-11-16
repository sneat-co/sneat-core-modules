// Copyright 2026 Sneat.app

package api4oauth

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/auth/contract4authority"
	"github.com/sneat-co/sneat-core-modules/auth/oauth/dal4oauth"
	"github.com/sneat-co/sneat-core-modules/auth/oauth/facade4oauth"
	"github.com/sneat-co/sneat-go-core/sneatauth"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/require"
)

type failedBrowserAuthority struct {
	ctx     context.Context
	cleanup context.CancelFunc
	err     error
}

func (failedBrowserAuthority) AuthorityRealm() string {
	return "https://auth.sneat.co" + sneatauth.ProductDelegationPath
}
func (failedBrowserAuthority) FirebaseProject() string { return "sneat-eur3-1" }
func (v failedBrowserAuthority) AuthenticateBrowserAuthority(context.Context, string) (context.Context, context.CancelFunc, error) {
	return v.ctx, v.cleanup, v.err
}
func (failedBrowserAuthority) VerifyProductBinding(context.Context, dal.ReadSession, contract4authority.Binding) error {
	panic("failed browser context must never reach binding persistence")
}

func TestAuthorityProductHTTPRejectsMiswiringAndUnverifiedContexts(t *testing.T) {
	port := failedBrowserAuthority{}
	store, err := dal4oauth.NewAuthorityProductStore(sneatcoretesting.NewMemoryDB(), port, time.Now)
	require.NoError(t, err)
	service, err := facade4oauth.NewAuthorityProductService(store, facade4oauth.ProductConfig{Config: facade4oauth.Config{PublicOrigin: "https://auth.sneat.co", Pepper: []byte("0123456789abcdef0123456789abcdef")}, FirebaseProject: "sneat-eur3-1"})
	require.NoError(t, err)
	web := testFirebaseWebConfig()
	_, err = NewProductHandler(service, web)
	require.Error(t, err)
	_, err = NewAuthorityProductHandler(nil, port, web)
	require.Error(t, err)
	_, err = NewAuthorityProductHandler(service, nil, web)
	require.Error(t, err)
	var nilPort *failedBrowserAuthority
	_, err = NewAuthorityProductHandler(service, nilPort, web)
	require.Error(t, err)
	bad := web
	bad.APIKey = ""
	_, err = NewAuthorityProductHandler(service, port, bad)
	require.Error(t, err)
	bad = web
	bad.ProjectID = "other-project"
	_, err = NewAuthorityProductHandler(service, port, bad)
	require.Error(t, err)

	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	for _, nativeCtx := range []context.Context{nil, context.Background(), canceled} {
		cleaned := false
		port = failedBrowserAuthority{ctx: nativeCtx, cleanup: func() { cleaned = true }}
		h, err := NewAuthorityProductHandler(service, port, web)
		require.NoError(t, err)
		for _, path := range []string{"/oauth/device/decision", "/oauth/authorize"} {
			cleaned = false
			w := productProtocolRequest(h, http.MethodPost, path, "application/json", "owned.fixture.token", strings.NewReader("{}"))
			require.Equal(t, http.StatusUnauthorized, w.Code)
			require.True(t, cleaned)
		}
	}
	port = failedBrowserAuthority{err: errors.New("owned-private-native-error")}
	h, err := NewAuthorityProductHandler(service, port, web)
	require.NoError(t, err)
	w := productProtocolRequest(h, http.MethodPost, "/oauth/device/decision", "application/json", "owned.fixture.token", strings.NewReader("{}"))
	require.Equal(t, http.StatusUnauthorized, w.Code)
	require.NotContains(t, w.Body.String(), "owned-private-native-error")
}

type fixedAdmission struct{ id string }

func (a fixedAdmission) AuthorityID() string                                { return a.id }
func (fixedAdmission) InviteGate() string                                   { return "" }
func (fixedAdmission) VerifyCurrent(context.Context, dal.ReadSession) error { return nil }

func TestAuthorityProductHTTPAdmitsVerifiedNativeContext(t *testing.T) {
	store, err := dal4oauth.NewAuthorityProductStore(sneatcoretesting.NewMemoryDB(), failedBrowserAuthority{}, time.Now)
	require.NoError(t, err)
	service, err := facade4oauth.NewAuthorityProductService(store, facade4oauth.ProductConfig{Config: facade4oauth.Config{PublicOrigin: "https://auth.sneat.co", Pepper: []byte("0123456789abcdef0123456789abcdef")}, FirebaseProject: "sneat-eur3-1"})
	require.NoError(t, err)
	cleaned := false
	port := failedBrowserAuthority{
		ctx:     contract4authority.WithAdmission(context.Background(), fixedAdmission{id: "authority-1"}),
		cleanup: func() { cleaned = true },
	}
	h, err := NewAuthorityProductHandler(service, port, testFirebaseWebConfig())
	require.NoError(t, err)
	w := productProtocolRequest(h, http.MethodPost, "/oauth/device/decision", "application/json", "owned.fixture.token", strings.NewReader("{}"))
	// Admission passed (not 401); the body then fails decision validation.
	require.Equal(t, http.StatusBadRequest, w.Code)
	require.Contains(t, w.Body.String(), "decision must be approve or deny")
	require.True(t, cleaned, "cleanup must run once the admitted request ends")
}
