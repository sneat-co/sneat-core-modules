package api4linkage

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/linkage/dbo4linkage"
	"github.com/sneat-co/sneat-core-modules/linkage/dto4linkage"
	"github.com/sneat-co/sneat-go-core/apicore"
	"github.com/sneat-co/sneat-go-core/apicore/verify"
	"github.com/sneat-co/sneat-go-core/facade"
)

// SpaceLinkFacade.Apply had no callers at all: the only registered Linkage
// route takes a different DTO and never reaches it, so the whole Space-link
// write path — command validation, the one-role-pair-per-edge rule and the
// SpaceLinkAuthorizer boundary — was unreachable from outside the process.
// This pins the route that closes that gap; a build that compiles the handler
// but stops registering it would otherwise look perfectly healthy.
func TestRegisterHttpRoutesRegistersTheSpaceLinkWritePath(t *testing.T) {
	registered := map[string]string{}
	RegisterHttpRoutes(func(method, path string, _ http.HandlerFunc) {
		if previous, duplicate := registered[path]; duplicate {
			t.Fatalf("path %q registered twice (%s and %s)", path, previous, method)
		}
		registered[path] = method
	})

	for path, wantMethod := range map[string]string{
		"/linkage/update_item_relationships": http.MethodPost,
		"/linkage/apply_space_link":          http.MethodPost,
	} {
		method, found := registered[path]
		if !found {
			t.Fatalf("route %q is not registered; registered routes: %v", path, registered)
		}
		if method != wantMethod {
			t.Fatalf("route %q registered for %s, want %s", path, method, wantMethod)
		}
	}
}

// The Core facade must be constructible at all: NewSpaceLinkFacade panics on a
// nil authorizer and NewSpaceLinkOwnerAuthorizer panics on a nil access
// authority, so a wiring regression shows up here as a panic rather than as a
// 500 on the first real request. SpaceLinkFacade holds a func field and so is
// not comparable; repeated calls are exercised for the panic, not for
// identity.
func TestCoreSpaceLinkFacadeIsWiredAndReusable(t *testing.T) {
	defer func() {
		if recovered := recover(); recovered != nil {
			t.Fatalf("building the Core Space link facade panicked: %v", recovered)
		}
	}()
	coreSpaceLinkFacade()
	coreSpaceLinkFacade()
}

func TestHttpHandlers(t *testing.T) {
	origVerify := apicore.VerifyAuthenticatedRequestAndDecodeBody
	defer func() { apicore.VerifyAuthenticatedRequestAndDecodeBody = origVerify }()

	apicore.VerifyAuthenticatedRequestAndDecodeBody = func(w http.ResponseWriter, r *http.Request, options verify.RequestOptions, request facade.Request) (facade.ContextWithUser, error) {
		return facade.NewContextWithUserID(r.Context(), "user1"), nil
	}

	_ = applySpaceLink(facade.NewContextWithUserID(context.Background(), "u1"), dto4linkage.SpaceLinkCommand{})

	origApply := applySpaceLink
	defer func() { applySpaceLink = origApply }()
	applyCalled := false
	applySpaceLink = func(ctx facade.ContextWithUser, request dto4linkage.SpaceLinkCommand) error {
		applyCalled = true
		return nil
	}

	origUpdate := updateItemRelationships
	defer func() { updateItemRelationships = origUpdate }()
	updateCalled := false
	updateItemRelationships = func(ctx facade.ContextWithUser, request dto4linkage.UpdateItemRequest) (record.DataWithID[string, *dbo4linkage.WithRelatedAndIDsAndUserID], error) {
		updateCalled = true
		return record.DataWithID[string, *dbo4linkage.WithRelatedAndIDsAndUserID]{}, nil
	}

	req := httptest.NewRequest(http.MethodPost, "/linkage/apply_space_link", nil)
	rec := httptest.NewRecorder()
	httpApplySpaceLink(rec, req)
	if !applyCalled {
		t.Fatal("expected applySpaceLink to be called")
	}

	req2 := httptest.NewRequest(http.MethodPost, "/linkage/update_item_relationships", nil)
	rec2 := httptest.NewRecorder()
	httpUpdateItemRelationships(rec2, req2)
	if !updateCalled {
		t.Fatal("expected updateItemRelationships to be called")
	}
}
