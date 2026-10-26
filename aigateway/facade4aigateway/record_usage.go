// Package facade4aigateway persists AI usage records into the ext/aigateway/usage
// collection. The host's metering implementation calls RecordUsage after every
// completion; product backends never call it directly.
package facade4aigateway

import (
	"context"
	"reflect"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/aigateway/dbo4aigateway"
	"github.com/sneat-co/sneat-go-core/facade"
)

// UsageCollection is the extension-owned collection of append-only AI usage records.
const UsageCollection = "usage"

// UsageRootKey is the owning extension for append-only usage records.
func UsageRootKey() *record.Key { return record.NewKeyWithID("ext", "aigateway") }

// RecordUsage validates and persists one usage record. The record is
// append-only and given a time-ordered auto-generated ID so the collection
// reads chronologically.
func RecordUsage(ctx context.Context, dbo *dbo4aigateway.UsageDbo) error {
	if err := dbo.Validate(); err != nil {
		return err
	}
	db, err := facade.GetSneatDB(ctx)
	if err != nil {
		return err
	}
	rec := record.NewRecordWithData(record.NewIncompleteKey(UsageCollection, reflect.String, UsageRootKey()), dbo)
	return db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Insert(ctx, rec, dal.WithTimeStampStringID(dal.TimeStampAccuracyMicrosecond, 36, 3))
	})
}
