package models4auth

import (
	dalrecord "github.com/dal-go/record"
	"reflect"
	"time"

	"errors"
)

// EmailingExtensionID owns the queued-email records in the Firestore placement
// registry (sneat-go-core firestorepolicy/root-collections.json).
const EmailingExtensionID = "emailing"

// EmailsCollection is the server-only collection of queued-email records:
// ext/emailing/emails/{id}.
const EmailsCollection = "emails"

// EmailKind is the collection name of queued-email records. Records live under
// NewEmailsParentKey(); the former root collection "EmailAddress" is refused by
// the root placement policy.
const EmailKind = EmailsCollection

// NewEmailsParentKey returns the ext/emailing parent key of queued-email records.
func NewEmailsParentKey() *dalrecord.Key {
	return dalrecord.NewKeyWithID("ext", EmailingExtensionID)
}

type Email struct {
	dalrecord.WithID[string]
	Data *EmailData
}

func NewEmailKey(id string) *dalrecord.Key {
	if id == "" {
		return dalrecord.NewIncompleteKey(EmailKind, reflect.String, NewEmailsParentKey())
	}
	return dalrecord.NewKeyWithParentAndID(NewEmailsParentKey(), EmailKind, id)
}

func NewEmail(id string, data *EmailData) Email {
	key := NewEmailKey(id)
	if data == nil {
		data = new(EmailData)
	}
	return Email{
		WithID: dalrecord.NewWithID(id, key, data),
		Data:   data,
	}
}

type EmailData struct { // TODO: move into dedicated package
	Status          string
	Error           string `firestore:",omitempty"`
	DtCreated       time.Time
	DtSent          time.Time
	Subject         string `firestore:",omitempty"`
	From            string `firestore:",omitempty"`
	To              string
	BodyText        string `firestore:",omitempty"`
	BodyHtml        string `firestore:",omitempty"`
	AwsSesMessageID string
}

//func (entity *EmailData) Load(ps []datastore.Property) error {
//	return datastore.LoadStruct(entity, ps)
//}

func (entity *EmailData) Validate() (err error) {
	if entity.Status == "" {
		err = errors.New("email.Status is empty")
		return
	}
	if entity.Subject == "" {
		err = errors.New("email.Subject is empty")
		return
	}
	if entity.From == "" {
		err = errors.New("email.From is empty")
		return
	}
	if entity.To == "" {
		err = errors.New("email.To is empty")
		return
	}
	if entity.DtCreated.IsZero() {
		entity.DtCreated = time.Now()
	}
	//if properties, err = datastore.SaveStruct(entity); err != nil {
	//	return
	//}
	//return gaedb.CleanProperties(properties, map[string]gaedb.IsOkToRemove{
	//	"DtSent":          gaedb.IsZeroTime,
	//	"AwsSesMessageID": gaedb.IsEmptyString,
	//	"Error":           gaedb.IsEmptyString,
	//	"BodyText":        gaedb.IsEmptyString,
	//	"BodyHtml":        gaedb.IsEmptyString,
	//})
	//return nil, nil
	return nil
}
