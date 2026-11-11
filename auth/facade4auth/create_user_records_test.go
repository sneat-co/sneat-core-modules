package facade4auth

import (
	"context"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/dalgo/mocks/mock_dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/spaceus/facade4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/dto4auth"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatauth"
	"github.com/stretchr/testify/assert"
	"github.com/strongo/strongoapp/appuser"
	"github.com/strongo/strongoapp/person"
	"go.uber.org/mock/gomock"
)

// fakeContactusSpaceContributor is a test double so auth tests that create default
// spaces do not depend on the contactus module (cycle-break).
type fakeContactusSpaceContributor struct{}

func (fakeContactusSpaceContributor) BuildSpaceCreationRecords(
	spaceID coretypes.SpaceID,
	_ string,
	_ briefs4contactus.ContactBrief,
	_ time.Time,
	_ string,
) ([]record.Record, error) {
	rec := record.NewRecordWithData(record.NewKeyWithParentAndID(record.NewKeyWithID("spaces", string(spaceID)), "ext", "contactus"), &struct{}{})
	rec.MarkAsChanged()
	rec.SetError(nil)
	return []record.Record{rec}, nil
}

func Test_InitUserRecord(t *testing.T) {
	ctx := context.Background()
	type args struct {
		user                  facade.UserContext
		userToCreate          dto4auth.DataToCreateUser
		isCreateDefaultSpaces bool
	}
	tests := []struct {
		name     string
		args     args
		wantUser dbo4userus.UserEntry
		wantErr  bool
	}{
		{
			name: "should_create_user_record",
			args: args{
				user:                  facade.NewUserContext("test_user_1"),
				isCreateDefaultSpaces: true,
				userToCreate: dto4auth.DataToCreateUser{
					AuthAccount: appuser.AccountKey{
						Provider: "password",
						ID:       "u1@example.com",
					},
					Names: person.NameFields{
						FirstName: "First",
						LastName:  "UserEntry",
					},
					IanaTimezone: "Europe/Paris",
					Email:        "u1@example.com",
					RemoteClient: dbmodels.RemoteClientInfo{
						HostOrApp:  "unit-test",
						RemoteAddr: "127.0.0.1",
					},
				},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {

			// SETUP MOCKS BEGINS

			mockCtrl := gomock.NewController(t)
			db := mock_dal.NewMockBackend(mockCtrl)
			db.EXPECT().Adapter().Return(dal.NewAdapter("test", "0")).AnyTimes()
			db.EXPECT().RunReadwriteTransaction(gomock.Any(), gomock.Any()).
				DoAndReturn(func(ctx context.Context, f dal.RWTxWorker, options ...dal.TransactionOption) error {
					isContextWithUser := gomock.Cond(func(ctx context.Context) bool {
						return facade.GetUserContext(ctx) != nil
					})
					tx := mock_dal.NewMockReadwriteTransaction(mockCtrl)
					tx.EXPECT().Get(isContextWithUser, gomock.Any()).Return(record.ErrRecordNotFound).AnyTimes() // TODO: Assert gets
					tx.EXPECT().Insert(isContextWithUser, gomock.Any()).Return(nil).Times(3)                     // user record + registration marker + outbox event
					tx.EXPECT().InsertMulti(isContextWithUser, gomock.Any()).Return(nil)                         // TODO: Assert inserts
					return f(ctx, tx)
				})

			sneatauth.GetUserInfo = func(ctx context.Context, uid string) (authUser *sneatauth.AuthUserInfo, err error) {
				authUser = &sneatauth.AuthUserInfo{
					AuthProviderUserInfo: &sneatauth.AuthProviderUserInfo{
						UID:        uid,
						ProviderID: "firebase",
					},
				}
				return
			}
			facade4spaceus.RegisterContactusSpaceContributor(fakeContactusSpaceContributor{})
			// SETUP MOCKS ENDS

			// TEST CALL BEGINS
			testCtx := facade.WithSneatDB(ctx, dal.NewDB(db))
			gotParams, err := CreateUserRecords(facade.NewContextWithUser(testCtx, tt.args.user), tt.args.userToCreate, tt.args.isCreateDefaultSpaces)
			// TEST CALL ENDS

			if (err != nil) != tt.wantErr {
				t.Errorf("createOrUpdateUserRecord() error = %v, wantErr %v", err, tt.wantErr)
				return
			}
			assert.Equal(t, tt.args.userToCreate.Email, gotParams.User.Data.Email)
		})
	}
}
