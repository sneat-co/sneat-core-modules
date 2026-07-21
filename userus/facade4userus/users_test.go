package facade4userus

import (
	"context"
	"fmt"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/userus/dal4userus"
	"github.com/stretchr/testify/assert"
)

func TestTxGetUsers(t *testing.T) {
	type args struct {
		ctx   context.Context
		tx    dal.ReadwriteTransaction
		users []record.Record
	}
	tests := []struct {
		name    string
		args    args
		wantErr assert.ErrorAssertionFunc
	}{
		{
			name: "nil tx",
			args: args{
				ctx:   context.Background(),
				tx:    nil,
				users: nil,
			},
			wantErr: func(t assert.TestingT, err error, i ...any) bool {
				return assert.Nil(t, err)
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.wantErr(t, dal4userus.TxGetUsers(tt.args.ctx, tt.args.tx, tt.args.users), fmt.Sprintf("TxGetUsers(%v, %v, %v)", tt.args.ctx, tt.args.tx, tt.args.users))
		})
	}
}
