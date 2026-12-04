package facade4wallet

import (
	"context"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
)

// InsertLegacyReceiptForTest stores an ordinary credit receipt under id,
// bypassing today's key checks, as data written before they existed.
func InsertLegacyReceiptForTest(ctx context.Context, tx dal.ReadwriteTransaction, userID, id string) error {
	m := &walletMoveIdempotencyDbo{Kind: "credit", Operation: "credit", Currency: "USD", Product: "onedollarspot", Amount: 1}
	m.CreatedAt = time.Now()
	return tx.Insert(ctx, record.NewRecordWithData(newWalletIdempotencyKey(userID, id), m))
}
