// Copyright 2026 Sneat.app

package facade4spaceus

import (
	"context"
	"strings"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/auth/contract4authority"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-go-core/facade"
)

// creationAuthorityGate prevents an enrolled product principal from creating
// an ungated Space through a generic alias that omitted native admission.
// Ordinary principals preserve their existing ungated creation behavior.
func creationAuthorityGate(ctx context.Context, reader dal.ReadSession, userID string) (string, error) {
	var claim struct {
		Version int `firestore:"version" json:"version"`
	}
	err := reader.Get(ctx, record.NewRecordWithData(contract4authority.PrincipalClaimKey(userID), &claim))
	admission, present := contract4authority.FromContext(ctx)
	if record.IsNotFound(err) && !present {
		return "", nil
	}
	if err != nil || !present || claim.Version != 1 || admission.AuthorityID() != userID {
		return "", facade.ErrUnauthorized
	}
	gate := admission.InviteGate()
	if len(gate) != 56 || !strings.HasPrefix(gate, "da1.") || dbo4spaceus.ValidateInviteGate(gate) != nil || admission.VerifyCurrent(ctx, reader) != nil {
		return "", facade.ErrUnauthorized
	}
	return gate, nil
}
