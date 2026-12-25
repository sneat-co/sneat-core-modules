// Package receipts4spaceus makes a change safe to repeat.
//
// An assistant that gets no answer cannot tell whether its request failed or
// only the answer was lost. It repeats the request with the same request ID. A
// receipt, saved in the transaction that made the change, tells the server that
// the change is already there.
//
// Specification: https://github.com/sneat-co/backstage/tree/main/spec/features/sneat-server/repeat-safe-changes
package receipts4spaceus

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/google/uuid"
	"github.com/sneat-co/sneat-core-modules/spaceus/dal4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/strongo/validation"
)

const (
	// Collection holds the receipts of one extension in one Space:
	// spaces/{spaceID}/ext/{extID}/assistantReceipts/{hash}
	//
	// Firestore deletes expired records of this collection group. No permanent
	// record may ever use this name.
	Collection = "assistantReceipts"

	// KeepFor is how long a receipt is kept. A client stops repeating a
	// request after 10 minutes, so this leaves ample room.
	KeepFor = 30 * 24 * time.Hour

	// connection tells connections of one person apart. All callers use the
	// account's own sign-in today. When assistants get grants of their own,
	// the grant ID goes here.
	connection = "account"
)

// ErrOtherContent is returned when a request ID comes back with other content.
var ErrOtherContent = fmt.Errorf("%w: this requestID was already used for a different change", facade.ErrConflict)

// WithRequestID is embedded in the request of a change that is safe to repeat.
type WithRequestID struct {
	// RequestID is a UUID that the client creates for one change and sends
	// again when it repeats that change. Without it no receipt is written.
	RequestID string `json:"requestID,omitempty"`
}

// ValidateRequestID accepts an empty ID or a UUID in its usual form.
func (v WithRequestID) ValidateRequestID() error {
	if v.RequestID == "" {
		return nil
	}
	if len(v.RequestID) != 36 || uuid.Validate(v.RequestID) != nil {
		return validation.NewErrBadRequestFieldValue("requestID", "must be a UUID like 123e4567-e89b-12d3-a456-426614174000")
	}
	return nil
}

// Applied tells the caller that a change had been made before this request.
type Applied struct {
	AppliedAt time.Time `json:"appliedAt"`
	// ResultIDs are the records of the first result, in their original order.
	// Some may have been changed or removed since.
	ResultIDs []string `json:"resultIDs"`
}

// ReceiptDbo is the stored receipt. It holds no content of the change.
type ReceiptDbo struct {
	UserID      string    `json:"userID" firestore:"userID"`
	Tool        string    `json:"tool" firestore:"tool"`
	ContentHash string    `json:"contentHash" firestore:"contentHash"`
	ResultIDs   []string  `json:"resultIDs" firestore:"resultIDs"`
	CreatedAt   time.Time `json:"createdAt" firestore:"createdAt"`
	ExpireAt    time.Time `json:"expireAt" firestore:"expireAt"`
}

// Validate returns an error if the record is not valid.
func (v *ReceiptDbo) Validate() error {
	for _, field := range []struct{ name, value string }{
		{"userID", v.UserID}, {"tool", v.Tool}, {"contentHash", v.ContentHash},
	} {
		if strings.TrimSpace(field.value) == "" {
			return validation.NewErrRecordIsMissingRequiredField(field.name)
		}
	}
	if v.CreatedAt.IsZero() {
		return validation.NewErrRecordIsMissingRequiredField("createdAt")
	}
	if !v.ExpireAt.After(v.CreatedAt) {
		return validation.NewErrBadRecordFieldValue("expireAt", "must be after createdAt")
	}
	return nil
}

// Change identifies one change of one extension.
type Change struct {
	ExtID coretypes.ExtID
	// Tool is a stable name of the operation, like "list_items_add".
	Tool      string
	RequestID string
	// Content is the request as the client sent it, before the server adds
	// anything that differs between two attempts, such as a time or a new ID.
	Content any
}

// Pending is a receipt that has not been saved. A nil Pending is valid and
// saves nothing.
type Pending struct {
	record record.Record
	dbo    *ReceiptDbo
}

// Begin must be called in the transaction of the change, before its first
// write, and by a worker of dal4spaceus with that worker's params.
//
// It checks access to the Space first. If applied is not nil, the change was
// made before: the caller writes nothing and answers with the first result.
// Otherwise it makes the change and then calls pending.Save.
//
// Without a request ID both are nil and nothing is read.
func Begin(
	ctx context.Context, tx dal.ReadwriteTransaction, params *dal4spaceus.SpaceWorkerParams, change Change,
) (pending *Pending, applied *Applied, err error) {
	if change.RequestID == "" {
		return nil, nil, nil
	}
	if err = (WithRequestID{RequestID: change.RequestID}).ValidateRequestID(); err != nil {
		return nil, nil, err
	}
	if change.ExtID == "" || change.Tool == "" {
		return nil, nil, errors.New("a receipt needs an extension and a tool")
	}
	if err = params.AuthorizeSpaceAccess(ctx, tx); err != nil {
		return nil, nil, err
	}
	content, err := json.Marshal(change.Content)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to encode the content of a change: %w", err)
	}
	contentHash := hash(string(content))

	userID := params.UserID()
	id := hash(userID, connection, change.Tool, strings.ToLower(change.RequestID))
	key := record.NewKeyWithParentAndID(dbo4spaceus.NewSpaceModuleKey(params.Space.ID, change.ExtID), Collection, id)

	stored := new(ReceiptDbo)
	storedRecord := record.NewRecordWithData(key, stored)
	switch err = tx.Get(ctx, storedRecord); {
	case err == nil:
		if stored.ContentHash != contentHash {
			return nil, nil, ErrOtherContent
		}
		return nil, &Applied{AppliedAt: stored.CreatedAt, ResultIDs: stored.ResultIDs}, nil
	case !record.IsNotFound(err):
		return nil, nil, fmt.Errorf("failed to read the receipt of a change: %w", err)
	}

	dbo := &ReceiptDbo{
		UserID:      userID,
		Tool:        change.Tool,
		ContentHash: contentHash,
		CreatedAt:   params.Started,
		ExpireAt:    params.Started.Add(KeepFor),
	}
	return &Pending{record: record.NewRecordWithData(key, dbo), dbo: dbo}, nil, nil
}

// Save writes the receipt with the IDs of the records that the change made or
// touched, in the order in which the answer returns them.
func (p *Pending) Save(ctx context.Context, tx dal.ReadwriteTransaction, resultIDs ...string) error {
	if p == nil {
		return nil
	}
	p.dbo.ResultIDs = slices.Clone(resultIDs)
	if p.dbo.ResultIDs == nil {
		p.dbo.ResultIDs = []string{}
	}
	if err := p.dbo.Validate(); err != nil {
		return fmt.Errorf("the receipt of a change is not valid: %w", err)
	}
	if err := tx.Insert(ctx, p.record); err != nil {
		return fmt.Errorf("failed to save the receipt of a change: %w", err)
	}
	return nil
}

// hash joins the parts so that no two lists of parts give the same text.
func hash(parts ...string) string {
	h := sha256.New()
	for _, part := range parts {
		_, _ = fmt.Fprintf(h, "%d:%s", len(part), part)
	}
	return hex.EncodeToString(h.Sum(nil))
}
