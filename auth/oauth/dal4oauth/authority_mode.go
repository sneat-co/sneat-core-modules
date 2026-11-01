// Copyright 2026 Sneat.app

package dal4oauth

import (
	"context"
	"reflect"
	"slices"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/auth/contract4authority"
	"github.com/sneat-co/sneat-core-modules/auth/oauth/const4oauth"
	"github.com/sneat-co/sneat-core-modules/auth/oauth/dbo4oauth"
	"github.com/sneat-co/sneat-core-modules/auth/oauth/facade4oauth"
	"github.com/sneat-co/sneat-go-core/sneatauth"
)

// NewAuthorityProductStore is the explicit reserved mode. The auth-owned bundle
// supplies its same database; no global store, routing or issuer is installed.
func NewAuthorityProductStore(db dal.DB, authority contract4authority.ProductAuthority, now func() time.Time) (*Store, error) {
	if nilAuthorityPort(authority) || sneatauth.ValidateProductDelegationRealm(authority.AuthorityRealm(), authority.FirebaseProject(), "") != nil {
		return nil, facade4oauth.ErrInvalidGrant
	}
	store, err := NewProductStore(db, now)
	if err != nil {
		return nil, err
	}
	store.authority, store.authorityRealm, store.authorityProject = authority, authority.AuthorityRealm(), authority.FirebaseProject()
	return store, nil
}

func nilAuthorityPort(value any) bool {
	if value == nil {
		return true
	}
	v := reflect.ValueOf(value)
	switch v.Kind() {
	case reflect.Pointer, reflect.Func, reflect.Map, reflect.Slice, reflect.Chan, reflect.Interface:
		return v.IsNil()
	default:
		return false
	}
}

// ProductAuthorityRealm/Project expose immutable wiring mode, not eligibility.
func (s *Store) ProductAuthorityRealm() string {
	if s == nil {
		return ""
	}
	return s.authorityRealm
}

func (s *Store) ProductAuthorityFirebaseProject() string {
	if s == nil {
		return ""
	}
	return s.authorityProject
}

type authoritySource struct {
	family                                                            sneatauth.CredentialFamily
	issuer, project, tenant, client, audience, product, user, binding string
	version, revision                                                 int64
	scopes                                                            []string
}

func deviceAuthority(v dbo4oauth.DeviceAuthorization) authoritySource {
	return authoritySource{v.CredentialFamily, v.CredentialIssuer, v.FirebaseProject, v.FirebaseTenant, v.ClientID, v.Audience, v.Product, v.UserID, v.AuthorityBindingID, v.AuthorityBindingVersion, v.AuthorityBindingRevision, v.Scopes}
}

func codeAuthority(v dbo4oauth.AuthorizationCode) authoritySource {
	return authoritySource{v.CredentialFamily, v.CredentialIssuer, v.FirebaseProject, v.FirebaseTenant, v.ClientID, v.Audience, v.Product, v.UserID, v.AuthorityBindingID, v.AuthorityBindingVersion, v.AuthorityBindingRevision, v.Scopes}
}

func (s *Store) guardSource(v authoritySource, bound bool) error {
	if s.authority == nil {
		if const4oauth.IsAuthorityClientIdentifier(v.client) || const4oauth.IsAuthorityClientIdentifier(v.audience) || v.version != 0 || v.binding != "" || v.revision != 0 {
			return facade4oauth.ErrInvalidGrant
		}
		return nil
	}
	if v.family != sneatauth.ProductDelegationFamily || v.issuer != s.authorityRealm || v.project != s.authorityProject || v.tenant != "" ||
		!const4oauth.IsAuthorityClientIdentifier(v.client) || v.audience != v.client || v.product != "datatug" || v.version != 1 || len(v.scopes) == 0 {
		return facade4oauth.ErrInvalidGrant
	}
	allowed := facade4oauth.DefaultClients()[const4oauth.ClientIDDataTugCLI].AllowedScopes
	seen := make(map[string]bool, len(v.scopes))
	for _, scope := range v.scopes {
		if seen[scope] || !slices.Contains(allowed, scope) {
			return facade4oauth.ErrInvalidGrant
		}
		seen[scope] = true
	}
	if bound {
		if v.user == "" || v.binding == "" || v.revision <= 0 {
			return facade4oauth.ErrInvalidGrant
		}
	} else if v.binding != "" || v.revision != 0 {
		return facade4oauth.ErrInvalidGrant
	}
	return nil
}

func (s *Store) guardDevice(v dbo4oauth.DeviceAuthorization, bound bool) error {
	return s.guardSource(deviceAuthority(v), bound)
}

func (s *Store) consentBinding(ctx context.Context, reader dal.ReadSession, userID string) (contract4authority.Binding, error) {
	admission, ok := contract4authority.FromContext(ctx)
	if s.authority == nil {
		if ok {
			return contract4authority.Binding{}, facade4oauth.ErrInvalidGrant
		}
		return contract4authority.Binding{}, nil
	}
	bound, boundOK := admission.(contract4authority.BindingAdmission)
	if !ok || !boundOK || ctx.Err() != nil || userID != bound.AuthorityID() || bound.InviteGate() == "" || bound.VerifyCurrent(ctx, reader) != nil {
		return contract4authority.Binding{}, facade4oauth.ErrInvalidGrant
	}
	value := contract4authority.Binding{AuthorityID: bound.AuthorityID(), BindingID: bound.BindingID(), Revision: bound.Revision()}
	if s.authority.VerifyProductBinding(ctx, reader, value) != nil || ctx.Err() != nil {
		return contract4authority.Binding{}, facade4oauth.ErrInvalidGrant
	}
	return value, nil
}

func (s *Store) verifySourceBinding(ctx context.Context, reader dal.ReadSession, v authoritySource) error {
	if ctx == nil || ctx.Err() != nil {
		return facade4oauth.ErrInvalidGrant
	}
	if err := s.guardSource(v, true); err != nil {
		return err
	}
	if s.authority != nil && (ctx.Err() != nil || s.authority.VerifyProductBinding(ctx, reader, contract4authority.Binding{AuthorityID: v.user, BindingID: v.binding, Revision: v.revision}) != nil || ctx.Err() != nil) {
		return facade4oauth.ErrInvalidGrant
	}
	return nil
}

func (s *Store) credentialMode(value sneatauth.ProductDelegation) bool {
	if s.authority == nil {
		return !const4oauth.IsAuthorityClientIdentifier(value.ClientID) && !const4oauth.IsAuthorityClientIdentifier(value.Audience)
	}
	return const4oauth.IsAuthorityClientIdentifier(value.ClientID) && value.Audience == value.ClientID && value.Product == "datatug" && value.Issuer == s.authorityRealm && value.FirebaseProject == s.authorityProject && value.FirebaseTenant == ""
}
