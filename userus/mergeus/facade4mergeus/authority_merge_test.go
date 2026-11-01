// Copyright 2026 Sneat.app

package facade4mergeus

import (
	"context"
	"errors"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/auth/contract4authority"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-core-modules/userus/mergeus/dbo4mergeus"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/require"
)

type authorityMergeTx struct {
	dal.ReadwriteTransaction
	failID string
	checks *[]string
	writes *int
}

func (t authorityMergeTx) Exists(ctx context.Context, key *record.Key) (bool, error) {
	*t.checks = append(*t.checks, key.ID.(string))
	if key.ID == t.failID {
		return false, errors.New("sensitive-owned-proof-error")
	}
	return t.ReadwriteTransaction.Exists(ctx, key)
}

func (t authorityMergeTx) Set(ctx context.Context, rec record.Record) error {
	(*t.writes)++
	return t.ReadwriteTransaction.Set(ctx, rec)
}

func TestExecuteMergeAuthorityFenceBeforeProviderLinkMutation(t *testing.T) {
	for _, tc := range []struct {
		name, protected, failID string
	}{
		{name: "ordinary merge unchanged"},
		{name: "protected survivor", protected: "u1"},
		{name: "protected losing principal", protected: "u2"},
		{name: "unreadable survivor claim", failID: "u1"},
		{name: "unreadable losing claim", failID: "u2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			raw := sneatcoretesting.NewMemoryDB()
			_, err := ProposeMerge(ctx, raw, "u1", "u2", dbo4mergeus.EvidenceVerifiedPhoneMatch, "owned merge fixture")
			require.NoError(t, err)
			require.NoError(t, ConfirmMerge(ctx, raw, "u1", "u2"))
			survivor, losing := createValidUserEntry("u1"), createValidUserEntry("u2")
			survivor.Data.Accounts = []string{"telegram:owned:111"}
			losing.Data.Accounts = []string{"telegram:owned:222"}
			require.NoError(t, raw.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				if err := tx.Insert(ctx, survivor.Record); err != nil {
					return err
				}
				if err := tx.Insert(ctx, losing.Record); err != nil {
					return err
				}
				if tc.protected != "" {
					// Existence fences even a malformed claim; no schema or caller
					// supplied claim payload may authorize an account merge.
					return tx.Insert(ctx, record.NewRecordWithData(contract4authority.PrincipalClaimKey(tc.protected), &struct{ Untrusted bool }{true}))
				}
				return nil
			}))
			// Compare persisted representations, including the store's timestamp
			// precision, rather than the pre-insert in-memory fixture values.
			beforeSurvivor, beforeLosing := dbo4userus.NewUserEntry("u1"), dbo4userus.NewUserEntry("u2")
			require.NoError(t, raw.Get(ctx, beforeSurvivor.Record))
			require.NoError(t, raw.Get(ctx, beforeLosing.Record))
			var checks []string
			writes := 0
			db := &mockDB{DB: raw, txWrapper: func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
				return authorityMergeTx{ReadwriteTransaction: tx, failID: tc.failID, checks: &checks, writes: &writes}
			}}
			err = ExecuteMerge(ctx, db, "u1", "u2", nil)
			if tc.protected == "" && tc.failID == "" {
				require.NoError(t, err)
				require.Equal(t, []string{"u1", "u2"}, checks)
				require.Equal(t, 3, writes)
			} else {
				require.ErrorIs(t, err, facade.ErrForbidden)
				require.NotContains(t, err.Error(), "sensitive-owned-proof-error")
				require.Zero(t, writes)
				if tc.protected == "u1" || tc.failID == "u1" {
					require.Equal(t, []string{"u1"}, checks)
				} else {
					require.Equal(t, []string{"u1", "u2"}, checks)
				}
			}
			actualSurvivor, actualLosing := dbo4userus.NewUserEntry("u1"), dbo4userus.NewUserEntry("u2")
			require.NoError(t, raw.Get(ctx, actualSurvivor.Record))
			require.NoError(t, raw.Get(ctx, actualLosing.Record))
			proposal := new(dbo4mergeus.MergeProposalDbo)
			require.NoError(t, raw.Get(ctx, record.NewRecordWithData(mergeProposalKey("u1", "u2"), proposal)))
			if err == nil {
				require.ElementsMatch(t, []string{"telegram:owned:111", "telegram:owned:222"}, actualSurvivor.Data.Accounts)
				require.Empty(t, actualLosing.Data.Accounts)
				require.Equal(t, "u1", actualLosing.Data.MergedIntoUserID)
				require.Equal(t, dbo4mergeus.MergeStatusExecuting, proposal.Status)
			} else {
				require.Equal(t, beforeSurvivor.Data, actualSurvivor.Data)
				require.Equal(t, beforeLosing.Data, actualLosing.Data)
				require.Equal(t, dbo4mergeus.MergeStatusConfirmed, proposal.Status)
			}
		})
	}
}
