package facade4invitus

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
)

// namingDB fails one operation, or the commit, with an error that names the record.
type namingDB struct {
	dal.DB
	fail  string
	cause error
	key   *record.Key
}

type namingTx struct {
	dal.ReadwriteTransaction
	db *namingDB
}

func (db *namingDB) named() error { return fmt.Errorf("%w: %v", db.cause, db.key) }

func (db *namingDB) RunReadwriteTransaction(ctx context.Context, f dal.RWTxWorker, options ...dal.TransactionOption) error {
	err := db.DB.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return f(ctx, namingTx{tx, db})
	}, options...)
	if err == nil && db.fail == "commit" {
		return db.named()
	}
	return err
}

func (tx namingTx) fails(operation string, key *record.Key) bool {
	tx.db.key = key
	return tx.db.fail == operation
}

func (tx namingTx) Get(ctx context.Context, r record.Record) error {
	if tx.fails("get", r.Key()) {
		return tx.db.named()
	}
	return tx.ReadwriteTransaction.Get(ctx, r)
}

func (tx namingTx) Insert(ctx context.Context, r record.Record, options ...dal.InsertOption) error {
	if tx.fails("insert", r.Key()) {
		return tx.db.named()
	}
	return tx.ReadwriteTransaction.Insert(ctx, r, options...)
}

func (tx namingTx) Update(ctx context.Context, key *record.Key, updates []update.Update, preconditions ...dal.Precondition) error {
	if tx.fails("update", key) {
		return tx.db.named()
	}
	return tx.ReadwriteTransaction.Update(ctx, key, updates, preconditions...)
}

// An error about an invite keeps its cause and does not name the code.
func TestErrorsOfWritesHideTheCode(t *testing.T) {
	request := newOnceTest(t).request
	random := request
	random.Invite.TargetType, random.Invite.TargetIDs, random.Invite.Pin = "", nil, "1234"
	kinds := ProductKinds{request.Invite.TargetType}
	codes := InviteCodes{Rule: shortRule, Max: 1, Of: groupCode}
	reserved := request
	reserved.Invite.Pin = "1234"
	for name, tc := range map[string]struct {
		operations []string
		stored     bool
		do         func(facade.ContextWithUser) error
	}{
		"once": {[]string{"insert", "commit"}, false, func(ctx facade.ContextWithUser) error {
			_, err := CreateMassInviteOnce(ctx, codes, request, remoteClientInfo)
			return err
		}},
		"reserved": {[]string{"get", "insert", "commit"}, false, func(ctx facade.ContextWithUser) error {
			_, err := CreateMassInviteWithID(ctx, groupCode(long, 0), reserved, remoteClientInfo)
			return err
		}},
		"random": {[]string{"get", "insert", "commit"}, false, func(ctx facade.ContextWithUser) error {
			_, err := CreateMassInvite(ctx, random, remoteClientInfo)
			return err
		}},
		"status": {[]string{"get", "update", "commit"}, true, func(ctx facade.ContextWithUser) error {
			_, err := kinds.SetStatus(ctx, groupCode(short, 0), "", dbo4invitus.InviteStatusRevoked)
			return err
		}},
	} {
		for _, operation := range tc.operations {
			t.Run(name+"/"+operation, func(t *testing.T) {
				db := &namingDB{DB: sneatcoretesting.NewMemoryDB(), cause: errors.New("storage is busy")}
				ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), "u1")
				if tc.stored {
					if _, err := CreateMassInviteOnce(ctx, codes, request, remoteClientInfo); err != nil {
						t.Fatal(err)
					}
				}
				db.fail = operation
				err := tc.do(ctx)
				code, _ := db.key.ID.(string)
				if !errors.Is(err, db.cause) || code == "" || strings.Contains(err.Error(), code) {
					t.Errorf("code %q: %v", code, err)
				}
			})
		}
	}
}
