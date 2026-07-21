package dbo4userus

import (
	"github.com/dal-go/record"
)

// Kind is defining collection name for users records
const Kind = "users"

// NewUserKey creates new user doc ref
func NewUserKey[T comparable](userID T) *record.Key {
	var zero T
	if userID == zero {
		panic("userID is empty value")
	}
	return record.NewKeyWithID(Kind, userID)
}

// NewUserKeys creates new api4meetingus doc refs
func NewUserKeys[T comparable](userIDs []T) (userKeys []*record.Key) {
	userKeys = make([]*record.Key, len(userIDs))
	for i, id := range userIDs {
		userKeys[i] = NewUserKey(id)
	}
	return userKeys
}
