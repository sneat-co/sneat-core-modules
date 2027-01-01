package api4spaceus

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/sneat-co/sneat-core-modules/invitus/facade4invitus"
	"github.com/sneat-co/sneat-core-modules/invitus/tries4invitus"
	"github.com/sneat-co/sneat-core-modules/linkage/dto4linkage"
	"github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/facade4spaceus"
	"github.com/sneat-co/sneat-go-core/apicore"
	"github.com/sneat-co/sneat-go-core/apicore/verify"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatauth"
	"github.com/strongo/strongoapp/with"
	"github.com/strongo/validation"
)

func mockAuth(t *testing.T, uid string) {
	origAuth := apicore.GetAuthTokenFromHttpRequest
	t.Cleanup(func() {
		apicore.GetAuthTokenFromHttpRequest = origAuth
	})
	apicore.GetAuthTokenFromHttpRequest = func(r *http.Request, authRequired bool) (*sneatauth.Token, error) {
		if uid == "" {
			return nil, errors.New("auth failed")
		}
		return &sneatauth.Token{UID: uid}, nil
	}
}

func mockVerifyAndDecode(t *testing.T, uid string) {
	mockAuth(t, uid)
	origV := apicore.VerifyAuthenticatedRequestAndDecodeBody
	t.Cleanup(func() {
		apicore.VerifyAuthenticatedRequestAndDecodeBody = origV
	})
	apicore.VerifyAuthenticatedRequestAndDecodeBody = func(w http.ResponseWriter, r *http.Request, options verify.RequestOptions, request facade.Request) (facade.ContextWithUser, error) {
		if uid == "" {
			w.WriteHeader(http.StatusUnauthorized)
			return nil, errors.New("unauthorized")
		}
		if r.Body != nil {
			_ = json.NewDecoder(r.Body).Decode(request)
		}
		return facade.NewContextWithUserID(r.Context(), uid), nil
	}
}

func createValidSpaceEntry(id coretypes.SpaceID) dbo4spaceus.SpaceEntry {
	space := dbo4spaceus.NewSpaceEntry(id)
	now := time.Now()
	space.Data.Type = coretypes.SpaceTypePersonal
	space.Data.Status = dbmodels.StatusActive
	space.Data.CreatedFields = with.CreatedFields{
		CreatedAtField: with.CreatedAtField{CreatedAt: now},
		CreatedByField: with.CreatedByField{CreatedBy: "u1"},
	}
	space.Data.UpdatedFields = with.UpdatedFields{
		UpdatedAt: now,
		UpdatedBy: "u1",
	}
	space.Data.Version = 1
	return space
}

func TestRegisterHttpRoutes(t *testing.T) {
	routes := make(map[string]http.HandlerFunc)
	RegisterHttpRoutes(func(method, path string, handler http.HandlerFunc) {
		routes[method+" "+path] = handler
	})
	expected := []string{
		"POST /v0/spaces/create_space",
		"POST /v0/spaces/register_space",
		"POST /v0/spaces/list_manageable",
		"GET /v0/spaces/my_spaces",
		"POST /v0/spaces/list_child_spaces",
		"POST /v0/spaces/create_child_space",
		"POST /v0/spaces/delete_space",
		"POST /v0/spaces/archive_space",
		"POST /v0/spaces/restore_space",
		"POST /v0/spaces/update_space_title",
		"POST /v0/space/join_info",
		"POST /v0/space/refuse_to_join_space",
		"POST /v0/space/add_metric",
		"POST /v0/space/remove_metrics",
		"GET /v0/space",
		"POST /v0/space/update_related",
	}
	for _, exp := range expected {
		if _, ok := routes[exp]; !ok {
			t.Errorf("missing route %s", exp)
		}
	}
}

func TestHttpPostAddMetric(t *testing.T) {
	origAdd := addMetric
	t.Cleanup(func() { addMetric = origAdd })

	t.Run("auth_failed", func(t *testing.T) {
		mockAuth(t, "")
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/v0/space/add_metric?id=s1", strings.NewReader(`{"title":"metric1"}`))
		httpPostAddMetric(w, r)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401, got %d", w.Code)
		}
	})

	t.Run("missing_id", func(t *testing.T) {
		mockAuth(t, "u1")
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/v0/space/add_metric", strings.NewReader(`{"title":"metric1"}`))
		httpPostAddMetric(w, r)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("expected 400, got %d", w.Code)
		}
	})

	t.Run("decode_failed", func(t *testing.T) {
		mockAuth(t, "u1")
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/v0/space/add_metric?id=s1", strings.NewReader(`invalid json`))
		httpPostAddMetric(w, r)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("expected 400, got %d", w.Code)
		}
	})

	t.Run("add_failed", func(t *testing.T) {
		mockAuth(t, "u1")
		addMetric = func(ctx facade.ContextWithUser, request facade4spaceus.AddSpaceMetricRequest) error {
			return errors.New("add metric failed")
		}
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/v0/space/add_metric?id=s1", strings.NewReader(`{"metric":{"title":"m1","mode":"personal","type":"bool"}}`))
		httpPostAddMetric(w, r)
		if w.Code != http.StatusInternalServerError {
			t.Fatalf("expected 500, got %d: %s", w.Code, w.Body.String())
		}
	})

	t.Run("add_success", func(t *testing.T) {
		mockAuth(t, "u1")
		addMetric = func(ctx facade.ContextWithUser, request facade4spaceus.AddSpaceMetricRequest) error {
			return nil
		}
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/v0/space/add_metric?id=s1", strings.NewReader(`{"metric":{"title":"m1","mode":"personal","type":"bool"}}`))
		httpPostAddMetric(w, r)
		if w.Code != http.StatusCreated {
			t.Fatalf("expected 201, got %d: %s", w.Code, w.Body.String())
		}
	})
}

func TestHttpPostCreateChildSpace(t *testing.T) {
	origCreate := createChildSpace
	t.Cleanup(func() { createChildSpace = origCreate })

	t.Run("auth_failed", func(t *testing.T) {
		mockVerifyAndDecode(t, "")
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/v0/spaces/create_child_space", strings.NewReader(`{}`))
		httpPostCreateChildSpace(w, r)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401, got %d", w.Code)
		}
	})

	t.Run("create_failed", func(t *testing.T) {
		mockVerifyAndDecode(t, "u1")
		createChildSpace = func(ctx facade.ContextWithUser, request dto4spaceus.CreateChildSpaceRequest) (dto4spaceus.CreateChildSpaceResponse, error) {
			return dto4spaceus.CreateChildSpaceResponse{}, errors.New("create child space failed")
		}
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/v0/spaces/create_child_space", strings.NewReader(`{}`))
		httpPostCreateChildSpace(w, r)
		if w.Code != http.StatusInternalServerError {
			t.Fatalf("expected 500, got %d: %s", w.Code, w.Body.String())
		}
	})

	t.Run("create_success", func(t *testing.T) {
		mockVerifyAndDecode(t, "u1")
		createChildSpace = func(ctx facade.ContextWithUser, request dto4spaceus.CreateChildSpaceRequest) (dto4spaceus.CreateChildSpaceResponse, error) {
			return dto4spaceus.CreateChildSpaceResponse{}, nil
		}
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/v0/spaces/create_child_space", strings.NewReader(`{}`))
		httpPostCreateChildSpace(w, r)
		if w.Code != http.StatusCreated {
			t.Fatalf("expected 201, got %d: %s", w.Code, w.Body.String())
		}
	})
}

func TestHttpPostCreateSpace(t *testing.T) {
	origCreate := createSpace
	t.Cleanup(func() { createSpace = origCreate })

	t.Run("team_space_rejected", func(t *testing.T) {
		mockVerifyAndDecode(t, "u1")
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/v0/spaces/create_space", strings.NewReader(`{"type":"team"}`))
		httpPostCreateSpace(w, r)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("expected 400, got %d: %s", w.Code, w.Body.String())
		}
	})

	t.Run("create_failed", func(t *testing.T) {
		mockVerifyAndDecode(t, "u1")
		createSpace = func(ctx facade.ContextWithUser, request dto4spaceus.CreateSpaceRequest) (facade4spaceus.CreateSpaceParams, error) {
			return facade4spaceus.CreateSpaceParams{}, errors.New("create space failed")
		}
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/v0/spaces/create_space", strings.NewReader(`{"type":"personal"}`))
		httpPostCreateSpace(w, r)
		if w.Code != http.StatusInternalServerError {
			t.Fatalf("expected 500, got %d", w.Code)
		}
	})

	t.Run("request_id_reused", func(t *testing.T) {
		mockVerifyAndDecode(t, "u1")
		createSpace = func(ctx facade.ContextWithUser, request dto4spaceus.CreateSpaceRequest) (facade4spaceus.CreateSpaceParams, error) {
			return facade4spaceus.CreateSpaceParams{}, facade4spaceus.NewCreateSpaceRequestIDReusedError("req-1")
		}
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/v0/spaces/create_space", strings.NewReader(`{"type":"group","title":"My Group","requestID":"req-1"}`))
		httpPostCreateSpace(w, r)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("expected 400, got %d: %s", w.Code, w.Body.String())
		}
		if !strings.Contains(w.Body.String(), "request_id_reused: ") {
			t.Fatalf("expected body to contain request_id_reused: , got %s", w.Body.String())
		}
	})

	t.Run("create_success", func(t *testing.T) {
		mockVerifyAndDecode(t, "u1")
		createSpace = func(ctx facade.ContextWithUser, request dto4spaceus.CreateSpaceRequest) (facade4spaceus.CreateSpaceParams, error) {
			return facade4spaceus.CreateSpaceParams{
				Space: createValidSpaceEntry("s1"),
			}, nil
		}
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/v0/spaces/create_space", strings.NewReader(`{"type":"personal"}`))
		httpPostCreateSpace(w, r)
		if w.Code != http.StatusCreated {
			t.Fatalf("expected 201, got %d", w.Code)
		}
	})
}

func TestHttpGetMySpaces(t *testing.T) {
	original := getMySpaces
	t.Cleanup(func() { getMySpaces = original })
	getMySpaces = func(ctx facade.ContextWithUser) (response dto4spaceus.MySpacesResponse, err error) {
		switch ctx.User().GetUserID() {
		case "u1":
			response.Spaces = []dto4spaceus.MySpace{{ID: "s1", Type: coretypes.SpaceTypeFamily}}
		default:
			err = errors.New("storage is down")
		}
		return
	}
	for _, tt := range []struct {
		userID string
		status int
		body   string
	}{
		{"", http.StatusUnauthorized, ""},
		{"u1", http.StatusOK, `{"spaces":[{"id":"s1","type":"family","title":""}]}`},
		{"u2", http.StatusInternalServerError, "storage is down"},
	} {
		mockAuth(t, tt.userID)
		w := httptest.NewRecorder()
		httpGetMySpaces(w, httptest.NewRequest(http.MethodGet, "/v0/spaces/my_spaces", nil))
		if w.Code != tt.status || !strings.Contains(w.Body.String(), tt.body) {
			t.Errorf("user %q got %d: %s", tt.userID, w.Code, w.Body.String())
		}
	}
}

func TestHttpGetSpace(t *testing.T) {
	origGet := getSpace
	t.Cleanup(func() { getSpace = origGet })

	t.Run("auth_failed", func(t *testing.T) {
		mockAuth(t, "")
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, "/v0/space?id=s1", nil)
		httpGetSpace(w, r)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401, got %d", w.Code)
		}
	})

	t.Run("get_failed", func(t *testing.T) {
		mockAuth(t, "u1")
		getSpace = func(ctx facade.ContextWithUser, id coretypes.SpaceID) (dbo4spaceus.SpaceEntry, error) {
			return dbo4spaceus.SpaceEntry{}, errors.New("not found")
		}
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, "/v0/space?id=s1", nil)
		httpGetSpace(w, r)
		if w.Code != http.StatusInternalServerError {
			t.Fatalf("expected 500, got %d", w.Code)
		}
	})

	t.Run("get_success", func(t *testing.T) {
		mockAuth(t, "u1")
		getSpace = func(ctx facade.ContextWithUser, id coretypes.SpaceID) (dbo4spaceus.SpaceEntry, error) {
			return createValidSpaceEntry(id), nil
		}
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, "/v0/space?id=s1", nil)
		httpGetSpace(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
		}
	})
}

func TestHttpPostGetSpaceJoinInfo(t *testing.T) {
	origJoin := getSpaceJoinInfo
	t.Cleanup(func() { getSpaceJoinInfo = origJoin })

	t.Run("verify_failed", func(t *testing.T) {
		origVerify := apicore.VerifyRequest
		defer func() { apicore.VerifyRequest = origVerify }()
		apicore.VerifyRequest = func(w http.ResponseWriter, r *http.Request, options verify.RequestOptions) (context.Context, error) {
			return nil, errors.New("bad origin")
		}
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/v0/space/join_info", nil)
		httpPostGetSpaceJoinInfo(w, r)
		if w.Code != http.StatusBadRequest && w.Code != http.StatusInternalServerError {
			t.Fatalf("expected error status, got %d", w.Code)
		}
	})

	t.Run("decode_failed", func(t *testing.T) {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/v0/space/join_info", strings.NewReader("bad json"))
		httpPostGetSpaceJoinInfo(w, r)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("expected 400, got %d", w.Code)
		}
	})

	t.Run("get_info_failed", func(t *testing.T) {
		getSpaceJoinInfo = func(ctx context.Context, request facade4invitus.JoinInfoRequest) (facade4invitus.JoinInfoResponse, error) {
			return facade4invitus.JoinInfoResponse{}, errors.New("invite expired")
		}
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/v0/space/join_info?id=inv1", strings.NewReader(`{"pin":"1234"}`))
		httpPostGetSpaceJoinInfo(w, r)
		if w.Code != http.StatusInternalServerError {
			t.Fatalf("expected 500, got %d", w.Code)
		}
	})

	t.Run("too_many_wrong_tries", func(t *testing.T) {
		getSpaceJoinInfo = func(context.Context, facade4invitus.JoinInfoRequest) (facade4invitus.JoinInfoResponse, error) {
			return facade4invitus.JoinInfoResponse{}, &tries4invitus.LimitedError{Wait: time.Minute}
		}
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/v0/space/join_info?id=inv1", strings.NewReader(`{"pin":"1234"}`))
		httpPostGetSpaceJoinInfo(w, r)
		if w.Code != http.StatusTooManyRequests {
			t.Fatalf("expected 429, got %d", w.Code)
		}
	})

	t.Run("get_info_success", func(t *testing.T) {
		getSpaceJoinInfo = func(ctx context.Context, request facade4invitus.JoinInfoRequest) (facade4invitus.JoinInfoResponse, error) {
			return facade4invitus.JoinInfoResponse{}, nil
		}
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/v0/space/join_info?id=inv1", strings.NewReader(`{"pin":"1234"}`))
		httpPostGetSpaceJoinInfo(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
		}
	})
}

func TestRefuseToJoinSpace(t *testing.T) {
	ctx := facade.NewContextWithUserID(context.Background(), "u1")

	// Validate fails: SpaceID is empty
	req := refuseToJoinSpaceRequest{}
	err := refuseToJoinSpace(ctx, req)
	if err == nil || !validation.IsValidationError(err) {
		t.Fatalf("expected validation error, got %v", err)
	}

	// Validate passes: returns not implemented
	req = refuseToJoinSpaceRequest{SpaceID: "s1"}
	err = refuseToJoinSpace(ctx, req)
	if err == nil || err.Error() != "not implemented" {
		t.Fatalf("expected not implemented error, got %v", err)
	}
}

func TestHttpPostRefuseToJoinSpace(t *testing.T) {
	t.Run("verify_failed", func(t *testing.T) {
		origVerify := apicore.VerifyRequestAndCreateUserContext
		defer func() { apicore.VerifyRequestAndCreateUserContext = origVerify }()
		apicore.VerifyRequestAndCreateUserContext = func(w http.ResponseWriter, r *http.Request, options verify.RequestOptions) (facade.ContextWithUser, error) {
			return nil, errors.New("verify error")
		}
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/v0/space/refuse_to_join_space", strings.NewReader(`{}`))
		httpPostRefuseToJoinSpace(w, r)
	})

	t.Run("bad_pin", func(t *testing.T) {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/v0/space/refuse_to_join_space?id=s1&pin=not_a_number", strings.NewReader(`{}`))
		httpPostRefuseToJoinSpace(w, r)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("expected 400, got %d: %s", w.Code, w.Body.String())
		}
	})

	t.Run("refuse_called", func(t *testing.T) {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/v0/space/refuse_to_join_space?id=s1&pin=1234", strings.NewReader(`{}`))
		httpPostRefuseToJoinSpace(w, r)
		// refuseToJoinSpace returns not implemented error
		if w.Code != http.StatusInternalServerError {
			t.Fatalf("expected 500, got %d: %s", w.Code, w.Body.String())
		}
	})
}

func TestHttpPostListChildSpaces(t *testing.T) {
	origList := listChildSpaces
	t.Cleanup(func() { listChildSpaces = origList })

	t.Run("list_failed", func(t *testing.T) {
		mockVerifyAndDecode(t, "u1")
		listChildSpaces = func(ctx facade.ContextWithUser, spaceID coretypes.SpaceID) ([]dto4spaceus.ChildSpaceBrief, error) {
			return nil, errors.New("list child spaces failed")
		}
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/v0/spaces/list_child_spaces", strings.NewReader(`{}`))
		httpPostListChildSpaces(w, r)
		if w.Code != http.StatusInternalServerError {
			t.Fatalf("expected 500, got %d", w.Code)
		}
	})

	t.Run("list_success", func(t *testing.T) {
		mockVerifyAndDecode(t, "u1")
		listChildSpaces = func(ctx facade.ContextWithUser, spaceID coretypes.SpaceID) ([]dto4spaceus.ChildSpaceBrief, error) {
			return []dto4spaceus.ChildSpaceBrief{{ID: "c1"}}, nil
		}
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/v0/spaces/list_child_spaces", strings.NewReader(`{}`))
		httpPostListChildSpaces(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", w.Code)
		}
	})
}

func TestHttpPostListManageableSpaces(t *testing.T) {
	origList := listActiveOrdinarySpacesForRoles
	t.Cleanup(func() { listActiveOrdinarySpacesForRoles = origList })

	t.Run("list_failed", func(t *testing.T) {
		mockVerifyAndDecode(t, "u1")
		listActiveOrdinarySpacesForRoles = func(ctx facade.ContextWithUser, extensionID coretypes.ExtID, roles []string) ([]contract4spaceus.ManagedSpace, error) {
			return nil, errors.New("directory error")
		}
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/v0/spaces/list_manageable", strings.NewReader(`{}`))
		httpPostListManageableSpaces(w, r)
		if w.Code != http.StatusInternalServerError {
			t.Fatalf("expected 500, got %d", w.Code)
		}
	})

	t.Run("list_nil_spaces", func(t *testing.T) {
		mockVerifyAndDecode(t, "u1")
		listActiveOrdinarySpacesForRoles = func(ctx facade.ContextWithUser, extensionID coretypes.ExtID, roles []string) ([]contract4spaceus.ManagedSpace, error) {
			return nil, nil
		}
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/v0/spaces/list_manageable", strings.NewReader(`{}`))
		httpPostListManageableSpaces(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", w.Code)
		}
	})

	t.Run("list_non_nil_spaces", func(t *testing.T) {
		mockVerifyAndDecode(t, "u1")
		listActiveOrdinarySpacesForRoles = func(ctx facade.ContextWithUser, extensionID coretypes.ExtID, roles []string) ([]contract4spaceus.ManagedSpace, error) {
			return []contract4spaceus.ManagedSpace{{SpaceID: "s1"}}, nil
		}
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/v0/spaces/list_manageable", strings.NewReader(`{}`))
		httpPostListManageableSpaces(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", w.Code)
		}
	})

	t.Run("default_func_invocation", func(t *testing.T) {
		defer func() {
			if r := recover(); r == nil {
				t.Fatal("expected panic from uninitialized GetSneatDB")
			}
		}()
		ctx := facade.NewContextWithUserID(context.Background(), "u1")
		_, _ = origList(ctx, "ext1", []string{"member"})
	})
}

func TestHttpPostRegisterSpace(t *testing.T) {
	origReg := registerSpace
	t.Cleanup(func() { registerSpace = origReg })

	t.Run("register_failed", func(t *testing.T) {
		mockVerifyAndDecode(t, "u1")
		registerSpace = func(ctx facade.ContextWithUser, request dto4spaceus.RegisterSpaceRequest) (dto4spaceus.RegisterSpaceResponse, error) {
			return dto4spaceus.RegisterSpaceResponse{}, errors.New("register failed")
		}
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/v0/spaces/register_space", strings.NewReader(`{}`))
		httpPostRegisterSpace(w, r)
		if w.Code != http.StatusInternalServerError {
			t.Fatalf("expected 500, got %d", w.Code)
		}
	})

	t.Run("register_success", func(t *testing.T) {
		mockVerifyAndDecode(t, "u1")
		registerSpace = func(ctx facade.ContextWithUser, request dto4spaceus.RegisterSpaceRequest) (dto4spaceus.RegisterSpaceResponse, error) {
			return dto4spaceus.RegisterSpaceResponse{SpaceID: "s1"}, nil
		}
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/v0/spaces/register_space", strings.NewReader(`{}`))
		httpPostRegisterSpace(w, r)
		if w.Code != http.StatusCreated {
			t.Fatalf("expected 201, got %d", w.Code)
		}
	})
}

func TestHttpPostRemoveMetrics(t *testing.T) {
	origRemove := removeMetrics
	t.Cleanup(func() { removeMetrics = origRemove })

	t.Run("auth_failed", func(t *testing.T) {
		mockAuth(t, "")
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/v0/space/remove_metrics", strings.NewReader(`{"spaceID":"s1","metrics":["m1"]}`))
		httpPostRemoveMetrics(w, r)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401, got %d", w.Code)
		}
	})

	t.Run("decode_failed", func(t *testing.T) {
		mockAuth(t, "u1")
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/v0/space/remove_metrics", strings.NewReader(`invalid json`))
		httpPostRemoveMetrics(w, r)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("expected 400, got %d", w.Code)
		}
	})

	t.Run("remove_failed", func(t *testing.T) {
		mockAuth(t, "u1")
		removeMetrics = func(ctx facade.ContextWithUser, request dto4spaceus.SpaceMetricsRequest) error {
			return errors.New("remove failed")
		}
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/v0/space/remove_metrics", strings.NewReader(`{"spaceID":"s1","metrics":["m1"]}`))
		httpPostRemoveMetrics(w, r)
		if w.Code != http.StatusInternalServerError {
			t.Fatalf("expected 500, got %d", w.Code)
		}
	})

	t.Run("remove_success", func(t *testing.T) {
		mockAuth(t, "u1")
		removeMetrics = func(ctx facade.ContextWithUser, request dto4spaceus.SpaceMetricsRequest) error {
			return nil
		}
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/v0/space/remove_metrics", strings.NewReader(`{"spaceID":"s1","metrics":["m1"]}`))
		httpPostRemoveMetrics(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
		}
	})
}

func TestHttpPostUpdateRelated(t *testing.T) {
	origUpdate := updateRelatedAndIDsOfSpaceItem
	t.Cleanup(func() { updateRelatedAndIDsOfSpaceItem = origUpdate })

	t.Run("update_failed", func(t *testing.T) {
		mockVerifyAndDecode(t, "u1")
		updateRelatedAndIDsOfSpaceItem = func(ctx facade.ContextWithUser, request dto4linkage.UpdateRelatedRequest) error {
			return errors.New("update related failed")
		}
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/v0/space/update_related", strings.NewReader(`{}`))
		httpPostUpdateRelated(w, r)
		if w.Code != http.StatusInternalServerError {
			t.Fatalf("expected 500, got %d", w.Code)
		}
	})

	t.Run("update_success", func(t *testing.T) {
		mockVerifyAndDecode(t, "u1")
		updateRelatedAndIDsOfSpaceItem = func(ctx facade.ContextWithUser, request dto4linkage.UpdateRelatedRequest) error {
			return nil
		}
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/v0/space/update_related", strings.NewReader(`{}`))
		httpPostUpdateRelated(w, r)
		if w.Code != http.StatusNoContent {
			t.Fatalf("expected 204, got %d", w.Code)
		}
	})
}
