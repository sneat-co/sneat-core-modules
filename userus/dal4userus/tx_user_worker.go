package dal4userus

import (
	"context"
	"fmt"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-go-core/facade"
)

// UserWorkerParams passes data to a space worker
type UserWorkerParams struct {
	Started     time.Time
	User        dbo4userus.UserEntry
	UserUpdates []update.Update
}

type userWorker = func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, userWorkerParams *UserWorkerParams) (err error)

var RunUserWorker = func(ctx facade.ContextWithUser, userRecordMustExists bool, worker userWorker) (err error) {
	userCtx := ctx.User()
	err = facade.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) (err error) {
		ctxWithUser := facade.NewContextWithUser(ctx, userCtx)
		return RunUserWorkerTx(ctxWithUser, tx, userCtx, userRecordMustExists, worker)
	})
	if err != nil {
		err = fmt.Errorf("failed inside transaction created by RunUserWorker(): %w", err)
	}
	return
}

var RunUserWorkerTx = func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, userCtx facade.UserContext, userRecordMustExists bool, worker userWorker) (err error) {
	if userCtx == nil {
		panic("userCtx == nil")
	}
	params := UserWorkerParams{
		User:    dbo4userus.NewUserEntry(userCtx.GetUserID()),
		Started: time.Now(),
	}
	if err = tx.Get(ctx, params.User.Record); err != nil {
		if record.IsNotFound(err) && !userRecordMustExists {
			params.User.Record.SetError(record.ErrRecordNotFound)
		} else {
			return fmt.Errorf("failed to load user record: %w", err)
		}
	} else if err = params.User.Data.Validate(); err != nil { // Do not validate if user record is not found
		err = dbo4userus.InvalidRecordError("user record loaded from DB is not valid", params.User.ID, err)
		return
	}
	if err = worker(ctx, tx, &params); err != nil {
		return fmt.Errorf("failed to execute spaceWorker: %w", err)
	}
	if err = params.User.Data.Validate(); err != nil {
		return dbo4userus.InvalidRecordError("user record is not valid after userWorker completion", params.User.ID, err)
	}
	if params.User.Record.HasChanged() {
		if params.User.Record.Exists() {
			if len(params.UserUpdates) > 0 {
				if err = TxUpdateUser(ctx, tx, params.Started, params.User.Key, params.UserUpdates); err != nil {
					return fmt.Errorf("failed to apply updates to user record: %w", err)
				}
			} else {
				if err = tx.Set(ctx, params.User.Record); err != nil {
					return fmt.Errorf("failed to update user record: %w", err)
				}
			}
		} else {
			if err = tx.Insert(ctx, params.User.Record); err != nil {
				return fmt.Errorf("failed to insert user record: %w", err)
			}
		}
	} else if len(params.UserUpdates) > 0 {
		return fmt.Errorf("user record is not marked as changed but there are updates to apply")
	}
	return
}
