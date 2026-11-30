package api4notificator

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/sneat-co/sneat-core-modules/notificator/facade4notificator"
	"github.com/sneat-co/sneat-go-core/apicore/verify"
	"github.com/sneat-co/sneat-go-core/facade"
)

// stubAuth swaps the auth+decode seam to inject an authenticated caller and decode
// the JSON body (mirrors the trackus/api4trackus handler-test convention).
func stubAuth(t *testing.T, userID string) {
	t.Helper()
	orig := verifyAuthenticatedRequestAndDecodeBody
	verifyAuthenticatedRequestAndDecodeBody = func(w http.ResponseWriter, r *http.Request, _ verify.RequestOptions, request facade.Request) (facade.ContextWithUser, error) {
		if err := json.NewDecoder(r.Body).Decode(request); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return nil, err
		}
		return facade.NewContextWithUserID(r.Context(), userID), nil
	}
	t.Cleanup(func() { verifyAuthenticatedRequestAndDecodeBody = orig })
}

// stubFacade swaps the facade seam so the handler test asserts wiring (userID +
// request pass-through, status codes) without a DB.
func stubFacade(t *testing.T, capture *facade4notificator.MarkNotificationReadRequest, capturedUserID *string, retErr error) {
	t.Helper()
	orig := markNotificationRead
	markNotificationRead = func(_ context.Context, userID string, req facade4notificator.MarkNotificationReadRequest) error {
		if capture != nil {
			*capture = req
		}
		if capturedUserID != nil {
			*capturedUserID = userID
		}
		return retErr
	}
	t.Cleanup(func() { markNotificationRead = orig })
}

func TestHttpPostMarkNotificationRead_OK(t *testing.T) {
	stubAuth(t, "u1")
	var gotReq facade4notificator.MarkNotificationReadRequest
	var gotUserID string
	stubFacade(t, &gotReq, &gotUserID, nil)

	body, _ := json.Marshal(map[string]string{"id": "eventius.happening.h1.e1", "spaceID": "space1"})
	req := httptest.NewRequest(http.MethodPost, "/v0/notificator/mark_notification_read", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	httpPostMarkNotificationRead(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
	}
	if gotUserID != "u1" {
		t.Fatalf("facade called with userID=%q, want u1", gotUserID)
	}
	if gotReq.ID != "eventius.happening.h1.e1" || gotReq.SpaceID != "space1" {
		t.Fatalf("facade called with req=%+v", gotReq)
	}
	var resp markNotificationReadResponse
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if !resp.OK {
		t.Fatalf("response ok=false: %s", w.Body.String())
	}
}

func TestHttpPostMarkNotificationRead_ForbiddenPropagates(t *testing.T) {
	stubAuth(t, "intruder")
	stubFacade(t, nil, nil, facade.ErrForbidden)

	body, _ := json.Marshal(map[string]string{"id": "x", "spaceID": "space1"})
	req := httptest.NewRequest(http.MethodPost, "/v0/notificator/mark_notification_read", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	httpPostMarkNotificationRead(w, req)

	if w.Code == http.StatusOK {
		t.Fatalf("forbidden must not return 200; body=%s", w.Body.String())
	}
}

func TestHttpPostMarkNotificationRead_ValidationErrorPropagates(t *testing.T) {
	stubAuth(t, "u1")
	stubFacade(t, nil, nil, errors.New("boom"))

	body, _ := json.Marshal(map[string]string{"id": "x"})
	req := httptest.NewRequest(http.MethodPost, "/v0/notificator/mark_notification_read", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	httpPostMarkNotificationRead(w, req)

	if w.Code == http.StatusOK {
		t.Fatalf("facade error must not return 200; body=%s", w.Body.String())
	}
}
