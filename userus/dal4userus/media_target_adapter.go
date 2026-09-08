package dal4userus

import (
	"context"
	"errors"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-ext-contracts/media/models4media"
)

// MediaTargetAdapter owns the denormalized global avatar reference on users/{uid}.
// The MediaLink remains authoritative in the shared media module.
type MediaTargetAdapter struct{}

func (MediaTargetAdapter) Current(ctx context.Context, tx dal.ReadwriteTransaction, target models4media.Target, role string) (*models4media.Ref, error) {
	if err := validateUserMediaTarget(target, role); err != nil {
		return nil, err
	}
	user := dbo4userus.NewUserEntry(target.ID)
	if err := tx.Get(ctx, user.Record); err != nil {
		return nil, err
	}
	return user.Data.AvatarMedia, nil
}

func (MediaTargetAdapter) Set(ctx context.Context, tx dal.ReadwriteTransaction, target models4media.Target, role string, ref *models4media.Ref) error {
	if err := validateUserMediaTarget(target, role); err != nil {
		return err
	}
	return tx.Update(ctx, dbo4userus.NewUserKey(target.ID), []update.Update{update.ByFieldName("avatarMedia", ref)})
}

func validateUserMediaTarget(target models4media.Target, role string) error {
	if target.Scope != models4media.TargetScopeRoot || target.Type != "user" || target.ID == "" || role != "avatar" {
		return errors.New("expected a root user avatar media target")
	}
	return nil
}
