package facade4wallet

import (
	"reflect"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/userus/dal4userus"
	"github.com/sneat-co/sneat-core-modules/wallet/const4wallet"
	"github.com/sneat-co/sneat-core-modules/wallet/dal4wallet"
	"github.com/sneat-co/sneat-core-modules/wallet/dbo4wallet"
	"github.com/sneat-co/sneat-go-core/facade"
)

// DefaultTransactionListLimit caps ListUserTransactions when no positive limit
// is supplied.
const DefaultTransactionListLimit = 50

// ListUserTransactions returns the user's wallet transactions newest-first (by
// createdAt), up to limit (<= 0 → DefaultTransactionListLimit). It backs a
// payment/transaction history the user can review and refund from; each entry's
// ID is the transaction id and Data carries type/amount/currency/charge id/
// createdAt/refund status.
func ListUserTransactions(ctx facade.ContextWithUser, limit int) ([]dal4wallet.TransactionEntry, error) {
	if limit <= 0 {
		limit = DefaultTransactionListLimit
	}
	userID := ctx.User().GetUserID()
	parent := dal4userus.NewUserExtKey(userID, const4wallet.ExtensionID)
	query := dal.From(dal.NewCollectionRef(const4wallet.TransactionsCollection, "", parent)).
		NewQuery().
		OrderBy(dal.DescendingField("createdAt")).
		Limit(limit).
		SelectIntoRecord(func() record.Record {
			return record.NewRecordWithData(
				record.NewIncompleteKey(const4wallet.TransactionsCollection, reflect.String, parent),
				new(dbo4wallet.WalletTransactionDbo),
			).SetError(nil)
		})

	db, err := facade.GetSneatDB(ctx)
	if err != nil {
		return nil, err
	}
	records, err := dal.ExecuteQueryAndReadAllToRecords(ctx, query, db)
	if err != nil {
		return nil, err
	}
	entries := make([]dal4wallet.TransactionEntry, 0, len(records))
	for _, rec := range records {
		entries = append(entries, dal4wallet.NewTransactionEntryFromRecord(rec))
	}
	return entries, nil
}

// TransactionsOfProduct keeps the entries that belong to a product wallet;
// an empty product keeps the entries that belong to no wallet (old rows, direct payments). The query
// itself stays unfiltered because a product filter would need a new composite
// index; every row carries its Product.
func TransactionsOfProduct(entries []dal4wallet.TransactionEntry, product string) []dal4wallet.TransactionEntry {
	var out []dal4wallet.TransactionEntry
	for _, e := range entries {
		if e.Data.Product == product {
			out = append(out, e)
		}
	}
	return out
}
