package dbo4userus

import (
	"reflect"

	"github.com/dal-go/record"
)

// UserEntry wraps UserDbo with dalgo record
type UserEntry struct {
	record.DataWithID[string, *UserDbo]
}

// GetID returns user ID - needed for BotsGoFramework
func (v UserEntry) GetID() string {
	return v.ID
}

// NewUserEntry creates new user context
func NewUserEntry(id string) (user UserEntry) {
	return NewUserEntryWithDbo(id, new(UserDbo))
}

// NewUserEntryWithDbo creates new user context with user DTO
func NewUserEntryWithDbo(id string, dto *UserDbo) (user UserEntry) {
	var key *record.Key
	if id == "" {
		key = record.NewIncompleteKey(Kind, reflect.String, nil)
	} else {
		key = NewUserKey(id)
	}
	user.WithID = record.WithID[string]{
		ID:     id,
		FullID: "users/" + id,
		Key:    key,
	}
	user.Data = dto
	user.Record = record.NewRecordWithData(user.Key, dto)
	return
}
