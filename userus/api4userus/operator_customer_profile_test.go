package api4userus

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/auth/facade4auth"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-core-modules/userus/dto4userus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
	"github.com/sneat-co/sneat-go-core/extension"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/strongo/strongoapp/person"
	"github.com/strongo/strongoapp/with"
)

func TestParseOperatorUIDAllowlistFailsClosed(t *testing.T) {
	for _, input := range []string{"", " , ", "operator-1,", "operator-1,operator-1", "bad uid", "../operator"} {
		if got, enabled := parseOperatorUIDAllowlist(input); enabled || len(got) != 0 {
			t.Errorf("parseOperatorUIDAllowlist(%q) = (%v, %v), want disabled", input, got, enabled)
		}
	}
	got, enabled := parseOperatorUIDAllowlist("operator-1,operator_2")
	if !enabled || len(got) != 2 || !got["operator-1"] || !got["operator_2"] {
		t.Fatalf("valid allowlist = (%v, %v)", got, enabled)
	}
}

func TestRegistrationAndOperatorRoutesAreOptInCompositionAndCatalogBound(t *testing.T) {
	registered := map[string]bool{}
	handle := extension.HTTPHandleFunc(func(method, path string, handler http.HandlerFunc) {
		if handler == nil {
			t.Fatalf("nil handler for %s %s", method, path)
		}
		registered[method+" "+path] = true
	})
	if err := RegisterHttpRoutesWithOptions(handle, "datatug", ""); err != nil {
		t.Fatal(err)
	}
	for _, route := range []string{
		"POST /v0/users/init_user_record",
		"GET " + OperatorCustomerProfileRoute,
	} {
		if !registered[route] {
			t.Errorf("composition did not register %s", route)
		}
	}
	if err := RegisterHttpRoutesWithOptions(handle, "not-a-catalog-app", "operator-1"); err == nil {
		t.Fatal("unknown host-bound app ID was accepted")
	}
}

func TestInitUserRecordRequestAcceptsOnlyClosedAppIDs(t *testing.T) {
	for _, appID := range []string{"sneat", "datatug"} {
		if err := (&dto4userus.InitUserRecordRequest{AppID: appID}).Validate(); err != nil {
			t.Errorf("known app %q rejected: %v", appID, err)
		}
	}
	if err := (&dto4userus.InitUserRecordRequest{AppID: "caller-chosen-label"}).Validate(); err == nil {
		t.Fatal("free-form app label was accepted")
	}
}

func TestReadOperatorCustomerProfileReturnsOnlyProjectionAndRegisteredApps(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), "operator-uid")
	const targetUID = "customer-uid"
	user := dbo4userus.NewUserEntry(targetUID)
	user.Data.Type = briefs4contactus.ContactTypePerson
	user.Data.Status = briefs4contactus.ContactStatusActive
	user.Data.Gender = "unknown"
	user.Data.AgeGroup = "unknown"
	user.Data.Names = &person.NameFields{FullName: "Customer Example"}
	user.Data.Email = "customer@example.test"
	user.Data.EmailVerified = true
	user.Data.CreatedBy = "test"
	user.Data.Created.Client = dbmodels.RemoteClientInfo{HostOrApp: "test", RemoteAddr: "127.0.0.1"}
	user.Data.Emails = map[string]*with.CommunicationChannelProps{
		"customer@example.test": {
			Type: "primary", Verified: true, AuthProvider: "password",
			CreatedFields: with.CreatedFields{
				CreatedAtField: with.CreatedAtField{CreatedAt: time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)},
				CreatedByField: with.CreatedByField{CreatedBy: "test"},
			},
		},
	}
	user.Data.CreatedAt = time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	if err := db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		if _, _, err := facade4auth.RecordUserAppRegistrationTx(ctx, tx, targetUID, "sneat", time.Now()); err != nil {
			return err
		}
		return tx.Insert(ctx, user.Record)
	}); err != nil {
		t.Fatal(err)
	}
	profile, err := readOperatorCustomerProfile(ctx, targetUID)
	if err != nil {
		t.Fatal(err)
	}
	if profile.FullName != "Customer Example" || profile.Email != "customer@example.test" || !profile.EmailVerified || len(profile.RegisteredApps) != 1 || profile.RegisteredApps[0].ID != "sneat" {
		t.Fatalf("profile projection = %+v", profile)
	}
	encoded, err := json.Marshal(profile)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"customer-uid", "operator-uid", "phone", "accessToken", "password"} {
		if strings.Contains(string(encoded), forbidden) {
			t.Errorf("profile projection contains %q: %s", forbidden, encoded)
		}
	}
	markerID, _ := facade4auth.RegistrationMarkerID(targetUID, "sneat")
	marker := record.NewRecordWithData(record.NewKeyWithID(facade4auth.RegistrationMarkerCollection, markerID), &struct{}{})
	if err := db.Get(context.Background(), marker); err != nil {
		t.Fatalf("registration marker not found after projection: %v", err)
	}
}
