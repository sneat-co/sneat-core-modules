package facade4spaceus

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/const4contactus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
)

var _ contract4spaceus.ReadSessionAccessAuthority = (*CurrentSpaceAccessAuthority)(nil)
var _ contract4spaceus.SpacePurchaseAuthority = (*CurrentSpaceAccessAuthority)(nil)

func (*CurrentSpaceAccessAuthority) AuthorizePurchaseInSession(ctx context.Context, reader dal.ReadSession, spaceID coretypes.SpaceID, actorID string) error {
	const unavailable = "current Space purchase authority is unavailable"
	if !validSpaceAccessReadSession(ctx, reader, spaceID) || !validSpaceAccessUserID(actorID) {
		return fmt.Errorf("%w: invalid Space purchase access request", facade.ErrUnauthorized)
	}
	space := dbo4spaceus.NewSpaceEntry(spaceID)
	actor := dbo4userus.NewUserEntry(actorID)
	if err := reader.GetMulti(ctx, []record.Record{space.Record, actor.Record}); err != nil || !space.Record.Exists() || !actor.Record.Exists() ||
		space.Data.Validate() != nil || actor.Data.Validate() != nil {
		return fmt.Errorf("%w: %s", facade.ErrUnauthorized, unavailable)
	}
	if err := validateOrdinarySpace(space.Data); err != nil {
		return err
	}
	if actor.Data.Status != dbmodels.StatusActive || actor.Data.MergedIntoUserID != "" ||
		!slices.Contains(space.Data.UserIDs, actorID) || !slices.Contains(actor.Data.SpaceIDs, string(spaceID)) || actor.Data.Spaces[string(spaceID)] == nil {
		return fmt.Errorf("%w: %s", facade.ErrUnauthorized, unavailable)
	}
	return validateCurrentRoles(spaceID, space.Data, actor.Data, actorID, []string{
		const4contactus.SpaceMemberRoleOwner,
		const4contactus.SpaceMemberRoleAdmin,
	})
}

func (*CurrentSpaceAccessAuthority) VerifyActiveOrdinarySpaceInSession(ctx context.Context, reader dal.ReadSession, spaceID coretypes.SpaceID, module string) error {
	if !validSpaceAccessSession(ctx, reader, spaceID, module) {
		return fmt.Errorf("%w: invalid Space access request", facade.ErrUnauthorized)
	}
	space := dbo4spaceus.NewSpaceEntry(spaceID)
	if err := reader.Get(ctx, space.Record); err != nil || !space.Record.Exists() || space.Data.Validate() != nil {
		return fmt.Errorf("%w: Space is unavailable", facade.ErrUnauthorized)
	}
	return validateEnabledOrdinarySpace(space.Data, module)
}

func (*CurrentSpaceAccessAuthority) VerifyCurrentMemberInSession(ctx context.Context, reader dal.ReadSession, spaceID coretypes.SpaceID, module, userID string) error {
	_, _, err := readCurrentSpaceMember(ctx, reader, spaceID, module, userID)
	return err
}

func (*CurrentSpaceAccessAuthority) AuthorizeCurrentRolesInSession(ctx context.Context, reader dal.ReadSession, spaceID coretypes.SpaceID, module, userID string, roles []string) error {
	requiredRoles, err := normalizedRequiredRoles(roles)
	if err != nil {
		return fmt.Errorf("%w: invalid Space role access request", facade.ErrUnauthorized)
	}
	space, user, err := readCurrentSpaceMember(ctx, reader, spaceID, module, userID)
	if err != nil {
		return err
	}
	return validateCurrentRoles(spaceID, space, user, userID, requiredRoles)
}

func readCurrentSpaceMember(ctx context.Context, reader dal.ReadSession, spaceID coretypes.SpaceID, module, userID string) (*dbo4spaceus.SpaceDbo, *dbo4userus.UserDbo, error) {
	unauthorized := fmt.Errorf("%w: current Space membership is unavailable", facade.ErrUnauthorized)
	if !validSpaceAccessSession(ctx, reader, spaceID, module) || !validSpaceAccessUserID(userID) {
		return nil, nil, unauthorized
	}
	space := dbo4spaceus.NewSpaceEntry(spaceID)
	user := dbo4userus.NewUserEntry(userID)
	if err := reader.GetMulti(ctx, []record.Record{space.Record, user.Record}); err != nil || !space.Record.Exists() || !user.Record.Exists() ||
		space.Data.Validate() != nil || user.Data.Validate() != nil {
		return nil, nil, unauthorized
	}
	if err := validateEnabledOrdinarySpace(space.Data, module); err != nil {
		return nil, nil, err
	}
	if user.Data.Status != dbmodels.StatusActive || user.Data.MergedIntoUserID != "" ||
		!slices.Contains(space.Data.UserIDs, userID) || !slices.Contains(user.Data.SpaceIDs, string(spaceID)) || user.Data.Spaces[string(spaceID)] == nil {
		return nil, nil, unauthorized
	}
	return space.Data, user.Data, nil
}

func validSpaceAccessSession(ctx context.Context, reader dal.ReadSession, spaceID coretypes.SpaceID, module string) bool {
	return validSpaceAccessReadSession(ctx, reader, spaceID) && isSafeAuthorityLabel(module)
}

func validSpaceAccessReadSession(ctx context.Context, reader dal.ReadSession, spaceID coretypes.SpaceID) bool {
	if ctx == nil || reader == nil || dbo4spaceus.ValidateSpaceID(spaceID) != nil {
		return false
	}
	// A typed nil interface is also unavailable; do not call its methods or
	// recover by reading the context database outside the owning transaction.
	v := reflect.ValueOf(reader)
	switch v.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return !v.IsNil()
	default:
		return true
	}
}

func validSpaceAccessUserID(id string) bool {
	if id == "" || !utf8.ValidString(id) || utf8.RuneCountInString(id) > 128 || strings.TrimSpace(id) != id || id == "." || id == ".." {
		return false
	}
	for _, r := range id {
		if unicode.IsControl(r) || r == '/' || r == '\\' {
			return false
		}
	}
	return true
}
