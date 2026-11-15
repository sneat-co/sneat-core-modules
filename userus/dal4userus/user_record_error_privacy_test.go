package dal4userus

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/strongo/strongoapp/person"
	"github.com/strongo/strongoapp/with"
	"github.com/strongo/validation"
)

// Values the user record holds that must never reach an error (and so a log): issue #394.
const (
	privacyEmail      = "private.person@example.test"
	privacyFirstName  = "Privatefirst"
	privacyLastName   = "Privatelast"
	privacyAccount    = "password:private.person@example.test"
	privacySpaceTitle = "Privatefirst household"
)

func assertNoUserValues(t *testing.T, err error, wantFields ...string) {
	t.Helper()
	if err == nil {
		t.Fatal("expected a validation error")
	}
	text := err.Error()
	for _, value := range []string{privacyEmail, privacyFirstName, privacyLastName, privacyAccount, privacySpaceTitle} {
		if strings.Contains(text, value) {
			t.Errorf("error text carries the user value %q: %s", value, text)
		}
	}
	if !strings.Contains(text, "userID=u1") {
		t.Errorf("error text lacks the user ID: %s", text)
	}
	for _, field := range wantFields {
		if !strings.Contains(text, field) {
			t.Errorf("error text lacks the failing field %q: %s", field, text)
		}
	}
	if errors.Unwrap(err) == nil || !validation.IsBadFieldValueError(err) {
		t.Errorf("error no longer unwraps to the validation error: %s", text)
	}
}

// privateInvalidUser is valid except for the field broken by breakIt, and holds personal values.
func privateInvalidUser(breakIt func(*dbo4userus.UserDbo)) func(rec record.Record) error {
	return func(rec record.Record) error {
		u := rec.Data().(*dbo4userus.UserDbo)
		*u = *createValidUserEntry("u1").Data
		u.Names = &person.NameFields{FirstName: privacyFirstName, LastName: privacyLastName}
		u.Email = privacyEmail
		emailProps := &with.CommunicationChannelProps{Type: "personal"}
		emailProps.CreatedAt, emailProps.CreatedBy = time.Now(), "u1"
		u.Emails = map[string]*with.CommunicationChannelProps{privacyEmail: emailProps}
		u.Accounts = []string{privacyAccount}
		breakIt(u)
		rec.SetError(nil)
		return nil
	}
}

func TestRunUserWorkerTxInvalidRecordErrorHasNoUserValues(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	ctx := facade.WithSneatDB(context.Background(), db)
	uCtx := facade.NewUserContext("u1")
	ctxWithUser := facade.NewContextWithUser(ctx, uCtx)
	noop := func(facade.ContextWithUser, dal.ReadwriteTransaction, *UserWorkerParams) error { return nil }

	for _, tc := range []struct {
		name    string
		breakIt func(*dbo4userus.UserDbo)
		field   string
	}{
		{name: "bad_country", breakIt: func(u *dbo4userus.UserDbo) { u.CountryID = "TOO_LONG_COUNTRY" }, field: "countryID"},
		{name: "invalid_emails_entry", breakIt: func(u *dbo4userus.UserDbo) {
			u.Emails[privacyEmail] = &with.CommunicationChannelProps{Type: "personal"} // no created fields
		}, field: "emails"},
		{name: "invalid_space_brief", breakIt: func(u *dbo4userus.UserDbo) {
			u.Spaces = map[string]*dbo4userus.UserSpaceBrief{"s1": {SpaceBrief: dbo4spaceus.SpaceBrief{
				Type: coretypes.SpaceTypeFamily, Title: privacySpaceTitle,
			}}}
			u.SpaceIDs = []string{"s1"}
		}, field: "spaces"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_ = db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				onLoad := mockTx{ReadwriteTransaction: tx, getHook: privateInvalidUser(tc.breakIt)}
				err := RunUserWorkerTx(ctxWithUser, onLoad, uCtx, true, noop)
				if err == nil || !strings.Contains(err.Error(), "user record loaded from DB is not valid") {
					t.Fatalf("on load: err = %v", err)
				}
				assertNoUserValues(t, err, tc.field)

				valid := mockTx{ReadwriteTransaction: tx, getHook: privateInvalidUser(func(*dbo4userus.UserDbo) {})}
				err = RunUserWorkerTx(ctxWithUser, valid, uCtx, true, func(_ facade.ContextWithUser, _ dal.ReadwriteTransaction, p *UserWorkerParams) error {
					tc.breakIt(p.User.Data)
					return nil
				})
				if err == nil || !strings.Contains(err.Error(), "user record is not valid after userWorker completion") {
					t.Fatalf("after the worker: err = %v", err)
				}
				assertNoUserValues(t, err, tc.field)
				return nil
			})
		})
	}
}
func TestInvalidUserRecordErrorWithoutFieldError(t *testing.T) {
	cause := errors.New("some " + privacyEmail + " problem")
	err := invalidUserRecordError("user record loaded from DB is not valid", "u1", cause)
	if strings.Contains(err.Error(), privacyEmail) || !strings.Contains(err.Error(), "fields=[unknown]") {
		t.Errorf("error = %s", err)
	}
	if !errors.Is(err, cause) {
		t.Error("error must still unwrap to its cause")
	}
}
