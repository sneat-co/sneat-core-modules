//go:build integration

package api4auth

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"cloud.google.com/go/firestore"
	firebase "firebase.google.com/go/v4"
	"github.com/dal-go/dalgo2firestore"
	"github.com/sneat-co/sneat-core-modules/auth/token4auth"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-go-core/apicore"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/sneatauth"
	"google.golang.org/api/option"
)

func TestAuthOnlyWithUserAcceptsFirebaseEmulatorTokenAndLoadsFirestoreUser(t *testing.T) {
	authHost := os.Getenv("FIREBASE_AUTH_EMULATOR_HOST")
	firestoreHost := os.Getenv("FIRESTORE_EMULATOR_HOST")
	projectID := os.Getenv("GCLOUD_PROJECT")
	if authHost == "" || firestoreHost == "" || projectID == "" {
		t.Skip("FIREBASE_AUTH_EMULATOR_HOST, FIRESTORE_EMULATOR_HOST and GCLOUD_PROJECT are required")
	}
	for _, host := range []string{authHost, firestoreHost} {
		if !strings.HasPrefix(host, "127.0.0.1:") && !strings.HasPrefix(host, "localhost:") {
			t.Fatalf("refusing non-local emulator host %q", host)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	app, err := firebase.NewApp(ctx, &firebase.Config{ProjectID: projectID})
	if err != nil {
		t.Fatal(err)
	}
	authClient, err := app.Auth(ctx)
	if err != nil {
		t.Fatal(err)
	}
	uid, idToken := createEmulatorUser(t, ctx, authHost, projectID)
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cleanupCancel()
		if cleanupErr := authClient.DeleteUser(cleanupCtx, uid); cleanupErr != nil {
			t.Errorf("delete Auth Emulator user: %v", cleanupErr)
		}
	})
	fsClient, err := firestore.NewClient(ctx, projectID, option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cleanupCancel()
		if _, cleanupErr := fsClient.Collection("users").Doc(uid).Delete(cleanupCtx); cleanupErr != nil {
			t.Errorf("delete Firestore Emulator user: %v", cleanupErr)
		}
		if cleanupErr := fsClient.Close(); cleanupErr != nil {
			t.Errorf("close Firestore Emulator client: %v", cleanupErr)
		}
	})
	if _, err = fsClient.Collection("users").Doc(uid).Set(ctx, map[string]any{"names": map[string]any{"firstName": "Emulator"}}); err != nil {
		t.Fatal(err)
	}

	previousAuth := apicore.GetAuthTokenFromHttpRequest
	t.Cleanup(func() { apicore.GetAuthTokenFromHttpRequest = previousAuth })
	apicore.GetAuthTokenFromHttpRequest = func(r *http.Request, required bool) (*sneatauth.Token, error) {
		raw := r.Header.Get("Authorization")
		if len(raw) <= len("Bearer ") || raw[:len("Bearer ")] != "Bearer " {
			return nil, fmt.Errorf("missing bearer token")
		}
		verified, verifyErr := authClient.VerifyIDToken(r.Context(), raw[len("Bearer "):])
		if verifyErr != nil {
			return nil, verifyErr
		}
		isAdmin, _ := verified.Claims["admin"].(bool)
		return &sneatauth.Token{UID: verified.UID, Issuer: verified.Issuer, IsAdmin: isAdmin, Original: verified}, nil
	}
	db := dalgo2firestore.NewDatabase("(default)", fsClient)

	called := false
	handler := AuthOnlyWithUser(func(_ context.Context, _ http.ResponseWriter, _ *http.Request, info token4auth.AuthInfo, user dbo4userus.UserEntry) {
		called = true
		if info.UserID != uid || user.ID != uid || user.Data == nil || user.Data.Names.FirstName != "Emulator" {
			t.Fatalf("wrong verified user: info=%+v user=%+v", info, user)
		}
	})
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Authorization", "Bearer "+idToken)
	req = req.WithContext(facade.WithSneatDB(req.Context(), db))
	rr := httptest.NewRecorder()
	handler(req.Context(), rr, req)
	if !called {
		t.Fatalf("handler not called: status=%d body=%s", rr.Code, rr.Body.String())
	}
}

func createEmulatorUser(t *testing.T, ctx context.Context, authHost, projectID string) (uid, idToken string) {
	t.Helper()
	payload, _ := json.Marshal(map[string]any{
		"email":    fmt.Sprintf("core-auth-%d@example.test", time.Now().UnixNano()),
		"password": "integration-password", "returnSecureToken": true,
	})
	url := fmt.Sprintf("http://%s/identitytoolkit.googleapis.com/v1/accounts:signUp?key=fake-api-key", authHost)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var result struct {
		LocalID string `json:"localId"`
		IDToken string `json:"idToken"`
	}
	if err = json.NewDecoder(resp.Body).Decode(&result); err != nil || resp.StatusCode != http.StatusOK || result.LocalID == "" || result.IDToken == "" {
		t.Fatalf("Auth Emulator signup failed: status=%d hasUID=%v hasToken=%v err=%v project=%s", resp.StatusCode, result.LocalID != "", result.IDToken != "", err, projectID)
	}
	return result.LocalID, result.IDToken
}
