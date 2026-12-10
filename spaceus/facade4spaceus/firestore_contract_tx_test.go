package facade4spaceus

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/dalgo/recordset"
	dalrecord "github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var (
	errDottedFieldName        = errors.New("field name with a '.' and no field path")
	errDuplicateDocumentWrite = errors.New("document written twice in a transaction")
	errDuplicateFieldPath     = errors.New("field path repeated, or a prefix of another, in one update")
	errBadFieldPath           = errors.New("update has no fields, or a field path with an empty segment")
	errTooManyWrites          = errors.New("more than 500 writes in a transaction")
)

// firestoreMaxWritesPerTransaction is Firestore's per-transaction write cap.
const firestoreMaxWritesPerTransaction = 500

// firestoreContractDB wraps the in-memory DB with the transaction rules that
// dalgo2memory relaxes but Firestore enforces:
//   - every read precedes the first write;
//   - a document is written at most once per transaction;
//   - an update never names a field path twice, nor a path and its prefix;
//   - a field name has no "." (dalgo2firestore wants a FieldPath for that);
//   - a transaction writes at most 500 documents.
//
// It also counts reads per document key, across transactions, so a test can
// prove a record is not read twice, and records how many documents each
// read-write transaction whose worker succeeded wrote.
type firestoreContractDB struct {
	dal.DB
	reads      map[string]int
	rwTxWrites []int
}

func newFirestoreContractDB(db dal.DB) *firestoreContractDB {
	return &firestoreContractDB{DB: db, reads: map[string]int{}}
}

func (db *firestoreContractDB) RunReadwriteTransaction(ctx context.Context, f dal.RWTxWorker, options ...dal.TransactionOption) error {
	return db.DB.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		contractTx := &firestoreContractTx{ReadwriteTransaction: tx, db: db, written: map[string]bool{}}
		err := f(ctx, contractTx)
		if err == nil {
			// Only a transaction that would commit counts.
			db.rwTxWrites = append(db.rwTxWrites, len(contractTx.written))
		}
		return err
	}, options...)
}

type firestoreContractTx struct {
	dal.ReadwriteTransaction
	db      *firestoreContractDB
	written map[string]bool
}

func (tx *firestoreContractTx) beforeRead(keys ...*dalrecord.Key) error {
	if len(tx.written) > 0 {
		return errReadAfterWrite
	}
	for _, key := range keys {
		tx.db.reads[key.String()]++
	}
	return nil
}

func (tx *firestoreContractTx) beforeWrite(keys ...*dalrecord.Key) error {
	for _, key := range keys {
		k := key.String()
		if tx.written[k] {
			return errDuplicateDocumentWrite
		}
		tx.written[k] = true
	}
	if len(tx.written) > firestoreMaxWritesPerTransaction {
		return errTooManyWrites
	}
	return nil
}

func checkFieldPaths(updates []update.Update) error {
	if len(updates) == 0 {
		return errBadFieldPath
	}
	paths := make([][]string, 0, len(updates))
	for _, u := range updates {
		path := []string(u.FieldPath())
		if len(path) == 0 {
			if strings.Contains(u.FieldName(), ".") {
				return errDottedFieldName
			}
			path = []string{u.FieldName()}
		}
		if slices.Contains(path, "") {
			return errBadFieldPath
		}
		for _, other := range paths {
			n := min(len(path), len(other))
			if slices.Equal(path[:n], other[:n]) {
				return errDuplicateFieldPath
			}
		}
		paths = append(paths, path)
	}
	return nil
}

func recordKeys(records []dalrecord.Record) []*dalrecord.Key {
	keys := make([]*dalrecord.Key, len(records))
	for i, r := range records {
		keys[i] = r.Key()
	}
	return keys
}

func (tx *firestoreContractTx) Get(ctx context.Context, record dalrecord.Record) error {
	if err := tx.beforeRead(record.Key()); err != nil {
		return err
	}
	return tx.ReadwriteTransaction.Get(ctx, record)
}

func (tx *firestoreContractTx) Exists(ctx context.Context, key *dalrecord.Key) (bool, error) {
	if err := tx.beforeRead(key); err != nil {
		return false, err
	}
	return tx.ReadwriteTransaction.Exists(ctx, key)
}

func (tx *firestoreContractTx) GetMulti(ctx context.Context, records []dalrecord.Record) error {
	if err := tx.beforeRead(recordKeys(records)...); err != nil {
		return err
	}
	return tx.ReadwriteTransaction.GetMulti(ctx, records)
}

func (tx *firestoreContractTx) ExecuteQueryToRecordsReader(ctx context.Context, query dal.Query) (dal.RecordsReader, error) {
	if err := tx.beforeRead(); err != nil {
		return nil, err
	}
	return tx.ReadwriteTransaction.ExecuteQueryToRecordsReader(ctx, query)
}

func (tx *firestoreContractTx) ExecuteQueryToRecordsetReader(ctx context.Context, query dal.Query, options ...recordset.Option) (dal.RecordsetReader, error) {
	if err := tx.beforeRead(); err != nil {
		return nil, err
	}
	return tx.ReadwriteTransaction.ExecuteQueryToRecordsetReader(ctx, query, options...)
}

func (tx *firestoreContractTx) Set(ctx context.Context, record dalrecord.Record) error {
	if err := tx.beforeWrite(record.Key()); err != nil {
		return err
	}
	return tx.ReadwriteTransaction.Set(ctx, record)
}

func (tx *firestoreContractTx) SetMulti(ctx context.Context, records []dalrecord.Record) error {
	if err := tx.beforeWrite(recordKeys(records)...); err != nil {
		return err
	}
	return tx.ReadwriteTransaction.SetMulti(ctx, records)
}

func (tx *firestoreContractTx) Insert(ctx context.Context, record dalrecord.Record, opts ...dal.InsertOption) error {
	if err := tx.beforeWrite(record.Key()); err != nil {
		return err
	}
	return tx.ReadwriteTransaction.Insert(ctx, record, opts...)
}

func (tx *firestoreContractTx) InsertMulti(ctx context.Context, records []dalrecord.Record, opts ...dal.InsertOption) error {
	if err := tx.beforeWrite(recordKeys(records)...); err != nil {
		return err
	}
	return tx.ReadwriteTransaction.InsertMulti(ctx, records, opts...)
}

func (tx *firestoreContractTx) Delete(ctx context.Context, key *dalrecord.Key) error {
	if err := tx.beforeWrite(key); err != nil {
		return err
	}
	return tx.ReadwriteTransaction.Delete(ctx, key)
}

func (tx *firestoreContractTx) DeleteMulti(ctx context.Context, keys []*dalrecord.Key) error {
	if err := tx.beforeWrite(keys...); err != nil {
		return err
	}
	return tx.ReadwriteTransaction.DeleteMulti(ctx, keys)
}

func (tx *firestoreContractTx) Update(ctx context.Context, key *dalrecord.Key, updates []update.Update, preconditions ...dal.Precondition) error {
	if err := checkFieldPaths(updates); err != nil {
		return err
	}
	if err := tx.beforeWrite(key); err != nil {
		return err
	}
	return tx.ReadwriteTransaction.Update(ctx, key, updates, preconditions...)
}

func (tx *firestoreContractTx) UpdateRecord(ctx context.Context, record dalrecord.Record, updates []update.Update, preconditions ...dal.Precondition) error {
	if err := checkFieldPaths(updates); err != nil {
		return err
	}
	if err := tx.beforeWrite(record.Key()); err != nil {
		return err
	}
	return tx.ReadwriteTransaction.UpdateRecord(ctx, record, updates, preconditions...)
}

func (tx *firestoreContractTx) UpdateMulti(ctx context.Context, keys []*dalrecord.Key, updates []update.Update, preconditions ...dal.Precondition) error {
	if err := checkFieldPaths(updates); err != nil {
		return err
	}
	if err := tx.beforeWrite(keys...); err != nil {
		return err
	}
	return tx.ReadwriteTransaction.UpdateMulti(ctx, keys, updates, preconditions...)
}

// dottedNameUpdate is an update no constructor builds (update.ByFieldName
// turns a dotted name into a path) but dalgo2firestore rejects.
type dottedNameUpdate struct{}

func (dottedNameUpdate) FieldName() string           { return "spaces.s1.title" }
func (dottedNameUpdate) FieldPath() update.FieldPath { return nil }
func (dottedNameUpdate) Value() any                  { return "x" }

func TestFirestoreContractDB_RejectsWhatFirestoreRejects(t *testing.T) {
	k1, k2 := dbo4userus.NewUserKey("u1"), dbo4userus.NewUserKey("u2")
	tooMany := make([]*dalrecord.Key, firestoreMaxWritesPerTransaction+1)
	for i := range tooMany {
		tooMany[i] = dbo4userus.NewUserKey(fmt.Sprintf("u%d", i))
	}
	for name, tc := range map[string]struct {
		worker dal.RWTxWorker
		want   error
	}{
		"read after write": {func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			if err := tx.Delete(ctx, k1); err != nil {
				return err
			}
			return tx.Get(ctx, dbo4userus.NewUserEntry("u2").Record)
		}, errReadAfterWrite},
		"document written twice": {func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			if err := tx.Delete(ctx, k1); err != nil {
				return err
			}
			return tx.DeleteMulti(ctx, []*dalrecord.Key{k2, k1})
		}, errDuplicateDocumentWrite},
		"same field path twice": {func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			return tx.Update(ctx, k1, []update.Update{update.ByFieldName("a", 1), update.ByFieldPath([]string{"a"}, 2)})
		}, errDuplicateFieldPath},
		"a path and its prefix": {func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			return tx.Update(ctx, k1, []update.Update{
				update.ByFieldPath([]string{"spaces", "s1", "title"}, "x"),
				update.ByFieldPath([]string{"spaces", "s1"}, nil),
			})
		}, errDuplicateFieldPath},
		"dotted field name": {func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			return tx.Update(ctx, k1, []update.Update{dottedNameUpdate{}})
		}, errDottedFieldName},
		"no updates": {func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			return tx.Update(ctx, k1, nil)
		}, errBadFieldPath},
		"more than 500 writes": {func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			return tx.DeleteMulti(ctx, tooMany)
		}, errTooManyWrites},
	} {
		t.Run(name, func(t *testing.T) {
			db := newFirestoreContractDB(sneatcoretesting.NewMemoryDB())
			err := db.RunReadwriteTransaction(context.Background(), tc.worker)
			require.ErrorIs(t, err, tc.want)
			assert.Empty(t, db.rwTxWrites, "a failed transaction is not recorded")
		})
	}
}

func TestFirestoreContractDB_RecordsCommittedWritesAndReads(t *testing.T) {
	db := newFirestoreContractDB(sneatcoretesting.NewMemoryDB())
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		if _, err := tx.Exists(ctx, dbo4userus.NewUserKey("u1")); err != nil {
			return err
		}
		return tx.DeleteMulti(ctx, []*dalrecord.Key{dbo4userus.NewUserKey("u1"), dbo4userus.NewUserKey("u2")})
	}))
	assert.Equal(t, []int{2}, db.rwTxWrites)
	assert.Equal(t, 1, db.reads[dbo4userus.NewUserKey("u1").String()])
}
