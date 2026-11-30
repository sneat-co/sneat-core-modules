package api4notificator

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/sneat-co/sneat-core-modules/notificator/facade4notificator"
	"github.com/sneat-co/sneat-go-core/facade"
)

func stubMarkAllFacade(t *testing.T, capReq *facade4notificator.MarkAllNotificationsReadRequest, capUserID *string, retErr error) {
	t.Helper()
	orig := markAllNotificationsRead
	markAllNotificationsRead = func(_ context.Context, userID string, req facade4notificator.MarkAllNotificationsReadRequest) error {
		if capReq != nil {
			*capReq = req
		}
		if capUserID != nil {
			*capUserID = userID
		}
		return retErr
	}
	t.Cleanup(func() { markAllNotificationsRead = orig })
}

func TestHttpPostMarkAllNotificationsRead_OK(t *testing.T) {
	stubAuth(t, "u1")
	var gotReq facade4notificator.MarkAllNotificationsReadRequest
	var gotUserID string
	stubMarkAllFacade(t, &gotReq, &gotUserID, nil)

	body, _ := json.Marshal(map[string]string{"spaceID": "space1"})
	req := httptest.NewRequest(http.MethodPost, "/v0/notificator/mark_all_notifications_read", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	httpPostMarkAllNotificationsRead(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
	}
	if gotUserID != "u1" {
		t.Fatalf("facade called with userID=%q, want u1", gotUserID)
	}
	if gotReq.SpaceID != "space1" {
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

// An empty body ({}) means "mark my own user-level inbox" — no spaceID.
func TestHttpPostMarkAllNotificationsRead_UserLevelEmptyBody(t *testing.T) {
	stubAuth(t, "u1")
	var gotReq facade4notificator.MarkAllNotificationsReadRequest
	var gotUserID string
	stubMarkAllFacade(t, &gotReq, &gotUserID, nil)

	req := httptest.NewRequest(http.MethodPost, "/v0/notificator/mark_all_notifications_read", bytes.NewReader([]byte("{}")))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	httpPostMarkAllNotificationsRead(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
	}
	if gotUserID != "u1" {
		t.Fatalf("facade called with userID=%q, want u1", gotUserID)
	}
	if gotReq.SpaceID != "" {
		t.Fatalf("user-level request must carry no spaceID, got %+v", gotReq)
	}
}

func TestHttpPostMarkAllNotificationsRead_ForbiddenPropagates(t *testing.T) {
	stubAuth(t, "intruder")
	stubMarkAllFacade(t, nil, nil, facade.ErrForbidden)

	body, _ := json.Marshal(map[string]string{"spaceID": "space1"})
	req := httptest.NewRequest(http.MethodPost, "/v0/notificator/mark_all_notifications_read", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	httpPostMarkAllNotificationsRead(w, req)

	if w.Code == http.StatusOK {
		t.Fatalf("forbidden must not return 200; body=%s", w.Body.String())
	}
}
