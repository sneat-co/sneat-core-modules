// Copyright 2026 Sneat.app

package authority

import (
	"context"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
)

// VerifySpaceRealmInSession admits only this product-authority namespace. It
// confers no membership, role, capability or database permission: the caller
// must still run the existing domain/Core checks on this same session.
// An old owner assigning a new authority ID into an ungated legacy Space is not
// a migration and cannot pass this fence.
func (s *Service) VerifySpaceRealmInSession(ctx context.Context, reader dal.ReadSession, actor VerifiedAuthority, spaceID coretypes.SpaceID) error {
	if dbo4spaceus.ValidateSpaceID(spaceID) != nil {
		return ErrDenied
	}
	if err := s.VerifyInSession(ctx, reader, actor); err != nil {
		return err
	}
	if err := s.verifySpaceRealm(ctx, reader, spaceID); err != nil {
		return err
	}
	if actor.original.Err() != nil || !s.validNative(ctx, actor.native) || !s.config.Now().Before(actor.ValidUntil()) {
		return ErrDenied
	}
	return nil
}

func (s *Service) verifySpaceRealm(ctx context.Context, reader dal.ReadSession, spaceID coretypes.SpaceID) error {
	if s == nil || ctx == nil || ctx.Err() != nil || nilPort(reader) || dbo4spaceus.ValidateSpaceID(spaceID) != nil {
		return ErrDenied
	}
	space := dbo4spaceus.NewSpaceEntry(spaceID)
	if err := reader.Get(ctx, space.Record); err != nil {
		return readError(err)
	}
	if !space.Record.Exists() || space.Data.Validate() != nil || space.Data.Status != dbmodels.StatusActive || space.Data.InviteGate != s.InviteGate() || ctx.Err() != nil {
		return ErrDenied
	}
	return nil
}
