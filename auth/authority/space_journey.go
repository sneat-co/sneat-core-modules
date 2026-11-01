// Copyright 2026 Sneat.app

package authority

import (
	"context"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/invitus/facade4invitus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/facade4spaceus"
)

// CreateSpace preserves normal Space creation under the mapped native actor.
func (s *Service) CreateSpace(ctx context.Context, actor VerifiedAuthority, request dto4spaceus.CreateSpaceRequest) (facade4spaceus.CreateSpaceParams, error) {
	bounded, cleanup, err := s.DomainContext(ctx, actor)
	if err != nil {
		return facade4spaceus.CreateSpaceParams{}, err
	}
	defer cleanup()
	return facade4spaceus.CreateSpace(bounded, request)
}

// RegisterSpace preserves normal registration and its resumable transactions.
func (s *Service) RegisterSpace(ctx context.Context, actor VerifiedAuthority, request dto4spaceus.RegisterSpaceRequest) (dto4spaceus.RegisterSpaceResponse, error) {
	bounded, cleanup, err := s.DomainContext(ctx, actor)
	if err != nil {
		return dto4spaceus.RegisterSpaceResponse{}, err
	}
	defer cleanup()
	return facade4spaceus.RegisterSpace(bounded, request)
}

// ClaimInvite admits only invitations created for this exact authority realm.
// Legacy ungated invites cannot transfer existing powers into a new principal.
func (s *Service) ClaimInvite(ctx context.Context, actor VerifiedAuthority, request facade4invitus.ClaimPersonalInviteRequest) (facade4invitus.ClaimPersonalInviteResponse, error) {
	bounded, cleanup, err := s.DomainContext(ctx, actor)
	if err != nil {
		return facade4invitus.ClaimPersonalInviteResponse{}, err
	}
	defer cleanup()
	check := func(ctx context.Context, reader dal.ReadSession, facts facade4invitus.ClaimAuthorityFacts) error {
		if facts.ClaimantID != actor.AuthorityID() || facts.SpaceGate != s.InviteGate() || facts.InviteGate != s.InviteGate() ||
			(facts.TargetUserID != "" && facts.TargetUserID != actor.AuthorityID()) {
			return ErrDenied
		}
		return s.VerifyInSession(ctx, reader, actor)
	}
	return facade4invitus.ClaimPersonalInviteWithOptions(bounded, request, facade4invitus.AllowGate(s.InviteGate()), facade4invitus.RequireCurrentClaimAuthority(check))
}
