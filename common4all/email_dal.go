package common4all

import (
	"context"
	"fmt"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/auth/models4auth"
)

type EmailDal interface {
	InsertEmail(ctx context.Context, tx dal.ReadwriteTransaction, entity *models4auth.EmailData) (models4auth.Email, error)
	UpdateEmail(ctx context.Context, tx dal.ReadwriteTransaction, email models4auth.Email) error
	GetEmailByID(ctx context.Context, tx dal.ReadSession, id string) (models4auth.Email, error)
}

type emailDal struct{}

// NewEmailDal creates the module-owned DALgo implementation of EmailDal.
func NewEmailDal() EmailDal {
	return emailDal{}
}

func (emailDal) InsertEmail(ctx context.Context, tx dal.ReadwriteTransaction, data *models4auth.EmailData) (email models4auth.Email, err error) {
	email = models4auth.NewEmail("", data)
	if err = tx.Insert(ctx, email.Record, dal.WithAdapterGeneratedID()); err != nil {
		return email, err
	}
	id, err := generatedEmailID(email.Record.Key())
	if err != nil {
		return models4auth.Email{}, err
	}
	email.ID = id
	return email, nil
}

func (emailDal) UpdateEmail(ctx context.Context, tx dal.ReadwriteTransaction, email models4auth.Email) error {
	return tx.Set(ctx, email.Record)
}

func (emailDal) GetEmailByID(ctx context.Context, tx dal.ReadSession, id string) (email models4auth.Email, err error) {
	email = models4auth.NewEmail(id, nil)
	return email, tx.Get(ctx, email.Record)
}

var _ EmailDal = emailDal{}

func generatedEmailID(key *dalrecord.Key) (string, error) {
	if key == nil {
		return "", fmt.Errorf("email DAL: adapter returned a nil generated key")
	}
	id, ok := key.ID.(string)
	if !ok || id == "" {
		return "", fmt.Errorf("email DAL: adapter generated invalid string ID %T(%v)", key.ID, key.ID)
	}
	return id, nil
}
