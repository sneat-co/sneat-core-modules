package referral4invitus

import (
	"context"
	"fmt"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
)

// Record placement, approved by the owner on 2026-11-16:
// users/{userID}/ext/invitus/products/{productID}. Invitus is a registered
// extension with default placement, so the user-owned path is allowed by the
// sneat-go-core firestorepolicy registry with no registry change.
const (
	extCollection      = "ext"
	extensionID        = "invitus"
	ProductsCollection = "products"
)

// ProductRecordKey is the key of userID's referral record for productID.
func ProductRecordKey(userID, productID string) *record.Key {
	ext := record.NewKeyWithParentAndID(dbo4userus.NewUserKey(userID), extCollection, extensionID)
	return record.NewKeyWithParentAndID(ext, ProductsCollection, productID)
}

// NewStore is the Firestore Store: one record per (person, product), read
// once per fix point or join acceptance and written at most once each.
func NewStore() Store { return dalStore{} }

type dalStore struct{}

// ReadTx returns the person's record, or a zero Record when there is none.
func (dalStore) ReadTx(ctx context.Context, tx dal.ReadSession, userID, productID string) (Record, error) {
	var rec Record
	if err := tx.Get(ctx, record.NewRecordWithData(ProductRecordKey(userID, productID), &rec)); err != nil {
		if record.IsNotFound(err) {
			return Record{}, nil
		}
		return Record{}, fmt.Errorf("failed to read referral record: %w", err)
	}
	return rec, nil
}

// WriteTx replaces the person's record after Validate.
func (dalStore) WriteTx(ctx context.Context, tx dal.ReadwriteTransaction, userID, productID string, r Record) error {
	if err := r.Validate(); err != nil {
		return err
	}
	return tx.Set(ctx, record.NewRecordWithData(ProductRecordKey(userID, productID), &r))
}
