// Copyright 2026 Sneat.app

package authority

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/auth/oauth/api4oauth"
	"github.com/sneat-co/sneat-core-modules/auth/oauth/dal4oauth"
	"github.com/sneat-co/sneat-core-modules/auth/oauth/facade4oauth"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/sneatauth"
)

// ProductOAuth owns the actual same-DB handler and joined reader. Its zero
// value refuses; callers cannot inject a raw reader/store or a client map.
type ProductOAuth struct {
	owner   *Service
	store   *dal4oauth.Store
	handler *api4oauth.Handler
}

type ProductOAuthConfig struct {
	Pepper   []byte
	Lifetime time.Duration
	Web      api4oauth.FirebaseWebConfig
}

func (s *Service) NewProductOAuth(config ProductOAuthConfig) (*ProductOAuth, error) {
	if s == nil {
		return nil, ErrDenied
	}
	// Snapshot the owner configuration. Enrollment/native verification remains
	// a separate operation; this constructor performs no I/O or activation.
	owner := *s
	store, err := dal4oauth.NewAuthorityProductStore(owner.config.DB, &owner, owner.config.Now)
	if err != nil {
		return nil, ErrDenied
	}
	service, err := facade4oauth.NewAuthorityProductService(store, facade4oauth.ProductConfig{Config: facade4oauth.Config{
		Pepper: config.Pepper, PublicOrigin: strings.TrimSuffix(owner.AuthorityRealm(), sneatauth.ProductDelegationPath), Now: owner.config.Now,
	}, FirebaseProject: owner.FirebaseProject(), Lifetime: config.Lifetime})
	if err != nil {
		return nil, ErrDenied
	}
	config.Web.OriginSecret = slices.Clone(config.Web.OriginSecret)
	handler, err := api4oauth.NewAuthorityProductHandler(service, &owner, config.Web)
	if err != nil {
		return nil, ErrDenied
	}
	return &ProductOAuth{owner: &owner, store: store, handler: handler}, nil
}

func (p *ProductOAuth) usable() bool {
	return p != nil && p.owner != nil && p.store != nil && p.handler != nil
}

func (p *ProductOAuth) contextCurrent(ctx context.Context) bool {
	if ctx == nil || ctx.Err() != nil {
		return false
	}
	deadline, exists := ctx.Deadline()
	return !exists || p.owner.config.Now().Before(deadline)
}

func (p *ProductOAuth) Handler() http.Handler {
	if !p.usable() {
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(http.StatusServiceUnavailable)
		})
	}
	return p.handler
}

// Lookup accepts a digest, matching Host's current-credential port. Domain
// data readers must use Read so their access checks share the same snapshot.
func (p *ProductOAuth) Lookup(ctx context.Context, digest string) (sneatauth.ProductDelegation, error) {
	if !p.usable() || !p.contextCurrent(ctx) {
		return sneatauth.ProductDelegation{}, ErrDenied
	}
	value, err := p.store.GetProductDelegation(ctx, digest)
	if err != nil {
		return sneatauth.ProductDelegation{}, productReadError(err)
	}
	if !p.contextCurrent(ctx) || value.ActiveAt(p.owner.config.Now()) != nil {
		return sneatauth.ProductDelegation{}, ErrDenied
	}
	return value.Clone(), nil
}

type readScope struct {
	owner     *ProductOAuth
	ctx       context.Context
	request   context.Context
	principal sneatauth.ProductDelegation
	until     time.Time
	active    atomic.Bool
	reader    dal.ReadSession
}

// ReadAuthority is callback-scoped read evidence, never native Admission.
// Copies share the closed scope; identity metadata is unusable after callback.
type ReadAuthority struct{ scope *readScope }

func (a ReadAuthority) current() bool {
	return a.scope != nil && a.scope.active.Load() && a.scope.owner.contextCurrent(a.scope.request) && a.scope.owner.contextCurrent(a.scope.ctx) && a.scope.owner.owner.config.Now().Before(a.scope.until)
}

func (a ReadAuthority) AuthorityID() string {
	if !a.current() {
		return ""
	}
	return a.scope.principal.UserID
}

func (a ReadAuthority) ValidUntil() time.Time {
	if !a.current() {
		return time.Time{}
	}
	return a.scope.until
}

// VerifySpaceRealm uses this callback's fixed session and credential lifetime.
// It checks only namespace; the caller still checks current domain membership.
func (a ReadAuthority) VerifySpaceRealm(spaceID coretypes.SpaceID) error {
	if !a.current() {
		return ErrDenied
	}
	if err := a.scope.owner.owner.verifySpaceRealm(a.scope.ctx, a.scope.reader, spaceID); err != nil {
		return err
	}
	if !a.current() {
		return ErrDenied
	}
	return nil
}

// readContext preserves cancellation/deadlines but no ambient host/native
// identity values. Domain readers derive the explicit actor from ReadAuthority
// and use the supplied session; there is no generic auth or mutation context.
type readContext struct{ context.Context }

func (readContext) Value(any) any { return nil }

// Read joins current credential/source/binding with domain reads on the exact
// same readonly session. Domain membership is as current as that session's
// snapshot; the post-callback lookup rechecks credential/source/binding only.
// Before releasing held or long-staged output, run a short fresh Read repeating
// every domain check, retaining the original request deadline and ValidUntil.
// Pure profile tokens cannot enter this data-read API.
// The callback must stage protected results privately, without writing to an
// external response or publishing other side effects. Read performs a fresh
// credential/binding check after the callback and may still refuse the result.
// Publish only after that release guard returns nil and the original request
// and captured ValidUntil remain current; discard staging on failure. This
// supplies a fresh domain snapshot, not atomic membership-and-network output.
// Read cannot roll back side effects performed by an arbitrary callback.
func (p *ProductOAuth) Read(ctx context.Context, bearer string, read func(context.Context, dal.ReadSession, ReadAuthority) error) error {
	if !p.usable() || !p.contextCurrent(ctx) || read == nil {
		return ErrDenied
	}
	digest, err := sneatauth.ProductDelegationDigest(bearer)
	if err != nil {
		return ErrDenied
	}
	initial, err := p.Lookup(ctx, digest)
	if err != nil {
		return err
	}
	bounded, cancel := context.WithDeadline(ctx, initial.ExpiresAt)
	defer cancel()
	clean := readContext{bounded}
	err = p.owner.config.DB.RunReadonlyTransaction(clean, func(txCtx context.Context, reader dal.ReadTransaction) error {
		// A database may supply a different callback context. Both its lifetime
		// and the original caller must govern admission, I/O and scoped evidence.
		if !p.contextCurrent(bounded) || !p.contextCurrent(txCtx) {
			return ErrDenied
		}
		until, _ := bounded.Deadline()
		joined, cancelTx := context.WithDeadline(txCtx, until)
		defer cancelTx()
		stopRequest := context.AfterFunc(bounded, cancelTx)
		defer stopRequest()
		current, err := p.store.GetProductDelegationInSession(joined, reader, digest)
		if err != nil {
			return err
		}
		if !sameProduct(current, initial) || !p.contextCurrent(bounded) || !p.contextCurrent(joined) || !slices.Contains(current.Scopes, "datatug:projects:read") {
			return ErrDenied
		}
		until, _ = joined.Deadline()
		scope := &readScope{owner: p, ctx: readContext{joined}, request: bounded, principal: current, until: until, reader: reader}
		func() {
			scope.active.Store(true)
			defer scope.active.Store(false)
			err = read(scope.ctx, reader, ReadAuthority{scope})
		}()
		if err != nil {
			return err
		}
		if !p.contextCurrent(bounded) || !p.contextCurrent(joined) || current.ActiveAt(p.owner.config.Now()) != nil {
			return ErrDenied
		}
		return nil
	})
	if err != nil {
		return productReadError(err)
	}
	// A pinned snapshot cannot see a later revoke. Re-read after closing it;
	// consumers additionally re-run Read with domain checks at output release.
	latest, err := p.Lookup(clean, digest)
	if err != nil {
		return err
	}
	if !p.contextCurrent(bounded) || !sameProduct(latest, initial) {
		return ErrDenied
	}
	return nil
}

func sameProduct(a, b sneatauth.ProductDelegation) bool {
	return a.Digest == b.Digest && a.Family == b.Family && a.Issuer == b.Issuer && a.FirebaseProject == b.FirebaseProject && a.FirebaseTenant == b.FirebaseTenant &&
		a.UserID == b.UserID && a.ClientID == b.ClientID && a.Audience == b.Audience && a.Product == b.Product && a.SourceID == b.SourceID &&
		a.IssuedAt.Equal(b.IssuedAt) && a.ExpiresAt.Equal(b.ExpiresAt) && slices.Equal(a.Scopes, b.Scopes) && a.RevokedAt == nil && b.RevokedAt == nil
}

func productReadError(err error) error {
	if errors.Is(err, ErrDenied) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, facade.ErrForbidden) || errors.Is(err, facade.ErrUnauthorized) ||
		errors.Is(err, facade4oauth.ErrInvalidGrant) || errors.Is(err, facade4oauth.ErrNotFound) || errors.Is(err, facade4oauth.ErrExpired) || errors.Is(err, facade4oauth.ErrRevoked) {
		return ErrDenied
	}
	return ErrUnavailable
}
