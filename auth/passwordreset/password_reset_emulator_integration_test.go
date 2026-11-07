//go:build integration

package passwordreset

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"cloud.google.com/go/firestore"
	firebase "firebase.google.com/go/v4"
	"firebase.google.com/go/v4/auth"
	"github.com/dal-go/dalgo2firestore"
	"google.golang.org/api/option"
)

func TestPasswordResetFirebaseAuthEmulatorJourney(t *testing.T) {
	authHost := os.Getenv("FIREBASE_AUTH_EMULATOR_HOST")
	if authHost == "" {
		t.Skip("FIREBASE_AUTH_EMULATOR_HOST is required")
	}
	if !strings.HasPrefix(authHost, "127.0.0.1:") && !strings.HasPrefix(authHost, "localhost:") {
		t.Fatal("refusing non-local Firebase Auth emulator host")
	}
	const projectID = "demo-password-reset"
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	app, err := firebase.NewApp(ctx, &firebase.Config{ProjectID: projectID})
	if err != nil {
		t.Fatal("initialize Firebase Auth emulator app")
	}
	client, err := app.Auth(ctx)
	if err != nil {
		t.Fatal("initialize Firebase Auth emulator client")
	}
	emailAddress := fmt.Sprintf("password-reset-%d@example.test", time.Now().UnixNano())
	user, err := client.CreateUser(ctx, (&auth.UserToCreate{}).Email(emailAddress).Password("initial-password-for-test"))
	if err != nil {
		t.Fatal("create disposable Firebase Auth emulator user")
	}
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cleanupCancel()
		if err := client.DeleteUser(cleanupCtx, user.UID); err != nil {
			t.Error("delete disposable Firebase Auth emulator user")
		}
	})

	generator, err := NewFirebaseLinkGeneratorWithProject(ctx, projectID)
	if err != nil {
		t.Fatal("initialize password reset link generator")
	}
	sender := new(recordingSender)
	service, err := NewService(Config{
		Products: []Product{{
			Origin: "https://datatug.app", Brand: "DataTug",
			ActionURL: "https://datatug.app/__/auth/action",
		}},
		LinkGenerator: generator,
		Sender:        sender,
		Limiter:       allowLimiter{},
	})
	if err != nil {
		t.Fatal("configure password reset service")
	}
	handler := registerTestHandler(t, service)
	request := httptest.NewRequest(http.MethodPost, RequestPasswordResetPath, strings.NewReader(`{"email":"`+emailAddress+`","returnUrl":"/login?from=reset"}`))
	request = request.WithContext(ctx)
	request.Header.Set("Origin", "https://datatug.app")
	request.RemoteAddr = "127.0.0.1:12345"
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusAccepted || len(sender.emails) != 1 {
		t.Fatalf("reset endpoint failed: status=%d sent=%d", response.Code, len(sender.emails))
	}
	message := sender.emails[0]
	if message.Subject != "Reset your DataTug password" {
		t.Fatalf("unexpected email subject %q", message.Subject)
	}
	linkStart := strings.Index(message.Text, "https://")
	if linkStart < 0 {
		t.Fatal("reset email did not contain a link")
	}
	resetLink := strings.Fields(message.Text[linkStart:])[0]
	parsedLink, err := url.Parse(resetLink)
	if err != nil {
		t.Fatal("parse reset link")
	}
	if got, want := parsedLink.Scheme+"://"+parsedLink.Host+parsedLink.Path, "https://datatug.app/__/auth/action"; got != want {
		t.Fatalf("reset action handler=%q, want %q", got, want)
	}
	query, err := url.ParseQuery(parsedLink.RawQuery)
	if err != nil || query.Get("mode") != "resetPassword" || query.Get("oobCode") == "" || query.Get("continueUrl") != "https://datatug.app/login?from=reset" {
		t.Fatal("reset link did not preserve Firebase action code and app continue URL")
	}
	newPassword := "new-password-for-test"
	if err = emulatorPost(ctx, authHost, "accounts:resetPassword", map[string]string{
		"oobCode": query.Get("oobCode"), "newPassword": newPassword,
	}); err != nil {
		t.Fatal("apply Firebase password reset")
	}
	if err = emulatorPost(ctx, authHost, "accounts:signInWithPassword", map[string]any{
		"email": emailAddress, "password": newPassword, "returnSecureToken": true,
	}); err != nil {
		t.Fatal("sign in with reset password")
	}
}

func TestDALLimiterFirestoreEmulatorAtomicAdmissions(t *testing.T) {
	firestoreHost := os.Getenv("FIRESTORE_EMULATOR_HOST")
	projectID := os.Getenv("GCLOUD_PROJECT")
	if firestoreHost == "" || projectID == "" {
		t.Skip("FIRESTORE_EMULATOR_HOST and GCLOUD_PROJECT are required")
	}
	if !strings.HasPrefix(firestoreHost, "127.0.0.1:") && !strings.HasPrefix(firestoreHost, "localhost:") {
		t.Fatal("refusing non-local Firestore emulator host")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	client, err := firestore.NewClient(ctx, projectID, option.WithoutAuthentication())
	if err != nil {
		t.Fatal("initialize Firestore emulator client")
	}
	t.Cleanup(func() {
		if err := client.Close(); err != nil {
			t.Error("close Firestore emulator client")
		}
	})
	db := &limiterDiagnosticDB{DB: dalgo2firestore.NewDatabase("(default)", client)}
	config := DALLimiterConfig{MaxRequestsPerKey: 1, MaxRequestsPerWindow: 8, Window: time.Hour}
	first, err := NewDALLimiter(db, config)
	if err != nil {
		t.Fatal("configure first distributed limiter")
	}
	second, err := NewDALLimiter(db, config)
	if err != nil {
		t.Fatal("configure second distributed limiter")
	}
	const sameKey = "email:integration-sha256-key"
	var wait sync.WaitGroup
	var admitted atomic.Int32
	var sameKeyAdmitted atomic.Int32
	for i := 0; i < 24; i++ {
		wait.Add(1)
		go func(i int) {
			defer wait.Done()
			limiter := first
			key := sameKey
			if i%2 == 1 {
				limiter = second
				key = emailKey(fmt.Sprintf("firestore-%d@example.test", i))
			}
			allowed, err := limiter.Allow(ctx, key)
			if err != nil {
				t.Errorf("Firestore limiter transaction failed")
				return
			}
			if allowed {
				admitted.Add(1)
				if key == sameKey {
					sameKeyAdmitted.Add(1)
				}
			}
		}(i)
	}
	wait.Wait()
	t.Logf("Firestore limiter diagnostics: %s", db.summary(ctx))
	if got := db.transactions.Load(); got != 24 {
		t.Fatalf("Firestore entered %d original-phase transactions, want 24", got)
	}
	if got := admitted.Load(); got != 8 {
		t.Fatalf("Firestore admitted %d requests, want global cap 8", got)
	}
	if got := sameKeyAdmitted.Load(); got > 1 {
		t.Fatalf("Firestore admitted %d concurrent requests for one key, want at most 1", got)
	}
	if allowed, err := second.Allow(ctx, sameKey); err != nil || allowed {
		t.Fatalf("shared Firestore key cooldown allowed=%v err=%v", allowed, err)
	}
	// A full global bucket cannot independently prove the per-key read.
	// Keep the original 24-writer phase and its deadline/assertions above;
	// exercise a populated native batch in a fresh controlled window below.
	t.Run("per-key cooldown with remaining global budget", func(t *testing.T) {
		proofCtx, stop := context.WithTimeout(context.Background(), 30*time.Second)
		defer stop()
		nextWindow := time.Now().Add(2 * config.Window)
		first.now = func() time.Time { return nextWindow }
		second.now = first.now
		if allowed, err := first.Allow(proofCtx, sameKey); err != nil || !allowed {
			t.Fatalf("new-window native admission allowed=%v err=%v", allowed, err)
		}
		if allowed, err := second.Allow(proofCtx, sameKey); err != nil || allowed {
			t.Fatalf("native per-key cooldown below global cap allowed=%v err=%v", allowed, err)
		}
		for _, id := range []string{"global", hashLimiterKey(sameKey)} {
			rec := newLimiterRecord(id)
			if err := db.Get(proofCtx, rec); err != nil {
				t.Fatal("read committed native cooldown counter")
			}
			if count := rec.Data().(*limiterCounter).Count; count != 1 {
				t.Fatalf("denied native request changed %s count to%d", id, count)
			}
		}
	})
	t.Run("cross-instance same-key admissions with remaining global budget", func(t *testing.T) {
		proofCtx, stop := context.WithTimeout(context.Background(), 30*time.Second)
		defer stop()
		// This separate window is beyond the cooldown subtest's fixed window.
		nextWindow := time.Now().Add(4 * config.Window)
		first.now = func() time.Time { return nextWindow }
		second.now = first.now
		for round := 1; round <= 4; round++ {
			key := emailKey(fmt.Sprintf("cross-instance-round-%d@example.test", round))
			start := make(chan struct{})
			results := make(chan emailGateResult, 2)
			callbacksBefore := db.callbacks.Load()
			for _, limiter := range []*DALLimiter{first, second} {
				go func() {
					<-start
					allowed, err := limiter.Allow(proofCtx, key)
					results <- emailGateResult{allowed, err}
				}()
			}
			close(start)
			admissions := 0
			for range 2 {
				result := <-results
				if result.err != nil {
					t.Errorf("cross-instance native transaction failed in round %d", round)
				}
				if result.allowed {
					admissions++
				}
			}
			t.Logf("Firestore cross-instance round=%d callbacks=%d admissions=%d diagnostics: %s", round, db.callbacks.Load()-callbacksBefore, admissions, db.summary(proofCtx))
			if t.Failed() || admissions != 1 {
				t.Fatalf("native round %d admitted %d requests, want exactly 1 with no errors", round, admissions)
			}
			for _, counter := range []struct {
				id    string
				count int
			}{{hashLimiterKey(key), 1}, {"global", round}} {
				rec := newLimiterRecord(counter.id)
				if err := db.Get(proofCtx, rec); err != nil {
					t.Fatal("read committed cross-instance counter")
				}
				if count := rec.Data().(*limiterCounter).Count; count != counter.count || count >= config.MaxRequestsPerWindow {
					t.Fatalf("native round %d counter count=%d, want %d below global cap", round, count, counter.count)
				}
			}
		}
	})
}

func emulatorPost(ctx context.Context, host, endpoint string, payload any) (resultErr error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	requestURL := fmt.Sprintf("http://%s/identitytoolkit.googleapis.com/v1/%s?key=fake-api-key", host, endpoint)
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, requestURL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := (&http.Client{Timeout: 10 * time.Second}).Do(request)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := response.Body.Close(); resultErr == nil && closeErr != nil {
			resultErr = errors.New("Firebase Auth emulator response close failed")
		}
	}()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("Firebase Auth emulator returned status %d", response.StatusCode)
	}
	return nil
}
