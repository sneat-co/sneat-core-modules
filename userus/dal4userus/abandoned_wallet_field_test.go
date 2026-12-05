package dal4userus

import (
	"context"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/require"
)

// TestUserLoadsWithAbandonedWalletField proves a profile stored before the
// wallet moved to Paymentus still loads, validates and saves. The embedded
// users/{uid}.wallet field is abandoned by founder ruling (2026-12-05, "Hard
// cut over - no migration"); the profile model no longer knows it, so the
// stored value is ignored on read and may be dropped by a full Set.
//
// The fixture is one the old model refused: a product key no host registers
// any more (askstage:EUR) and a negative balance. It is stored as a raw
// document, so the test needs no wallet type and compiles with or without one.
func TestUserLoadsWithAbandonedWalletField(t *testing.T) {
	ctx := context.Background()
	db := sneatcoretesting.NewMemoryDB()
	const userID = "u-abandoned-wallet"

	stored := validUserDocument(t)
	stored["wallet"] = map[string]any{
		"askstage:EUR": map[string]any{"balance": -1, "held": 5, "lastTransaction": map[string]any{}},
		"legacy":       map[string]any{"balance": 3},
	}
	// Store the raw document, as Firestore holds it today.
	require.NoError(t, db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, record.NewRecordWithData(dbo4userus.NewUserKey(userID), &stored))
	}))
	require.Contains(t, readRawUser(t, db, userID), "wallet", "the fixture stores the abandoned field")

	loaded := dbo4userus.NewUserEntry(userID)
	require.NoError(t, db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		if err := GetUser(ctx, tx, loaded); err != nil {
			return err
		}
		if err := loaded.Data.Validate(); err != nil {
			return err
		}
		return tx.Set(ctx, loaded.Record)
	}), "a profile carrying an abandoned wallet loads and saves")

	reloaded := dbo4userus.NewUserEntry(userID)
	require.NoError(t, db.Get(ctx, reloaded.Record))
	require.NoError(t, reloaded.Data.Validate())
	require.NotContains(t, readRawUser(t, db, userID), "wallet", "a full Set drops the abandoned field")
}

// readRawUser reads the stored user document as raw fields.
func readRawUser(t *testing.T, db dal.DB, userID string) map[string]any {
	t.Helper()
	raw := map[string]any{}
	require.NoError(t, db.Get(context.Background(), record.NewRecordWithData(dbo4userus.NewUserKey(userID), &raw)))
	return raw
}

// validUserDocument returns a minimal valid stored profile as raw fields.
func validUserDocument(t *testing.T) map[string]any {
	t.Helper()
	return map[string]any{
		"type":     "person",
		"gender":   "unknown",
		"ageGroup": "unknown",
		"status":   "active",
		"names": map[string]any{
			"firstName": "Firstname",
			"lastName":  "Lastname",
			"fullName":  "Firstname Lastname",
		},
		"createdAt": "2026-12-05T10:00:00Z",
		"createdBy": "user",
		"created": map[string]any{
			"client": map[string]any{"hostOrApp": "unit-test", "remoteAddr": "127.0.0.1"},
		},
		"preferredLocale": "en-US",
		"primaryCurrency": "EUR",
		"countryID":       "IE",
	}
}
