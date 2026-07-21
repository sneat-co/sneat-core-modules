package facade4auth

import (
	"context"
	"errors"
	"strconv"

	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/auth/models4auth"
)

func NewUserVkKey(vkUserID int64) *record.Key {
	return record.NewKeyWithID(models4auth.UserVkKind, strconv.FormatInt(vkUserID, 10))
}

type UserVkDalGae struct {
}

func NewUserVkDalGae() UserVkDalGae {
	return UserVkDalGae{}
}

func (UserVkDalGae) GetUserVkByID(_ context.Context, vkUserID int64) (vkUser models4auth.UserVk, err error) {
	//vkUserKey := NewUserVkKey(ctx, vkUserID)
	//var vkUserEntity models.UserVkEntity
	//if err = gaedb.Get(ctx, vkUserKey, &vkUserEntity); err != nil {
	//	if err == datastore.ErrNoSuchEntity {
	//		err = db.NewErrNotFoundByIntID(models.UserVkKind, vkUserID, nil)
	//	}
	//	return
	//}
	//vkUser = models.UserVk{IntegerID: db.NewIntID(vkUserID), UserVkEntity: &vkUserEntity}
	return vkUser, errors.New("not implemented")
}

func (UserVkDalGae) SaveUserVk(_ context.Context, userVk models4auth.UserVk) (err error) {
	//k := NewUserVkKey(ctx, userVk.ContactID)
	//_, err = gaedb.Put(ctx, k, userVk)
	return errors.New("not implemented")
}
