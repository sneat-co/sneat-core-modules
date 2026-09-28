package dbo4userus

import (
	"strings"
	"testing"
	"time"

	"github.com/sneat-co/sneat-core-modules/wallet/dbo4wallet"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/const4contactus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/strongo/strongoapp/with"
)

func assertPanic(t *testing.T, name string, f func()) {
	t.Helper()
	defer func() {
		if r := recover(); r == nil {
			t.Fatalf("%s: expected panic", name)
		}
	}()
	f()
}

func TestUserBotsFwAdapter(t *testing.T) {
	u := createTestUserDbo()
	adapter := u.BotsFwAdapter()

	// SetPreferredLocale
	if err := adapter.SetPreferredLocale("es-ES"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if u.PreferredLocale != "es-ES" {
		t.Fatalf("expected es-ES, got %s", u.PreferredLocale)
	}

	// SetNames with all empty strings
	if err := adapter.SetNames("", "", ""); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// SetNames when u.Names is nil
	u.Names = nil
	if err := adapter.SetNames("John", "Doe", "John Doe"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if u.Names.FirstName != "John" || u.Names.LastName != "Doe" || u.Names.FullName != "John Doe" {
		t.Fatalf("names not set properly: %+v", u.Names)
	}

	// SetNames when fields already set (does not overwrite)
	if err := adapter.SetNames("Jane", "Smith", "Jane Smith"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if u.Names.FirstName != "John" {
		t.Fatalf("expected John, got %s", u.Names.FirstName)
	}
}

func TestWithUserIDs_SetUserID(t *testing.T) {
	w := &WithUserIDs{}
	w.SetUserID("s1", "u1")
	if w.UserIDs["s1"] != "u1" {
		t.Fatalf("expected u1, got %s", w.UserIDs["s1"])
	}
	w.SetUserID("s2", "u2")
	if w.UserIDs["s2"] != "u2" {
		t.Fatalf("expected u2, got %s", w.UserIDs["s2"])
	}
}

func TestUserDbo_SetSpaceBrief(t *testing.T) {
	u := createTestUserDbo()
	brief := &UserSpaceBrief{
		Type:  coretypes.SpaceTypePersonal,
		Roles: []string{const4contactus.SpaceMemberRoleOwner},
	}

	// Panic on empty spaceID
	assertPanic(t, "empty spaceID", func() {
		u.SetSpaceBrief("", brief)
	})

	// Panic on nil brief
	assertPanic(t, "nil brief", func() {
		u.SetSpaceBrief("s1", nil)
	})

	// Add first space brief
	updates := u.SetSpaceBrief("s1", brief)
	if len(updates) != 2 {
		t.Fatalf("expected 2 updates, got %d", len(updates))
	}
	if u.Spaces["s1"] != brief || len(u.SpaceIDs) != 1 || u.SpaceIDs[0] != "s1" {
		t.Fatalf("state unexpected: %+v", u)
	}

	// Add again (already in SpaceIDs)
	updates2 := u.SetSpaceBrief("s1", brief)
	if len(updates2) != 1 {
		t.Fatalf("expected 1 update when already in SpaceIDs, got %d", len(updates2))
	}
}

func TestUserDbo_SetBotUserID(t *testing.T) {
	u := createTestUserDbo()
	u.SetBotUserID("telegram", "bot1", "user123")
	if len(u.Accounts) == 0 {
		t.Fatal("expected account to be added")
	}
}

func TestUserDbo_Validate_Branches(t *testing.T) {
	// ContactBase.Validate fails
	u := createTestUserDbo()
	u.Status = ""
	if err := u.Validate(); err == nil {
		t.Fatal("expected error on invalid ContactBase")
	}

	// SmsStats.Validate fails
	u = createTestUserDbo()
	u.SmsStats.SmsCount = -1
	if err := u.Validate(); err == nil {
		t.Fatal("expected error on invalid SmsStats")
	}

	// EmailsField.Validate fails
	u = createTestUserDbo()
	u.Emails = map[string]*with.CommunicationChannelProps{
		"invalid-email": {},
	}
	if err := u.Validate(); err == nil {
		t.Fatal("expected error on invalid EmailsField")
	}

	// PhonesField.Validate fails
	u = createTestUserDbo()
	u.Phones = map[string]*with.CommunicationChannelProps{
		"invalid-phone": {},
	}
	if err := u.Validate(); err == nil {
		t.Fatal("expected error on invalid PhonesField")
	}

	// Gender validation fails on ContactBase (unknown value)
	u = createTestUserDbo()
	u.Gender = "invalid_gender"
	if err := u.Validate(); err == nil {
		t.Fatal("expected error on invalid Gender in ContactBase")
	}

	// Gender validation fails on line 196 (empty gender is allowed for location in ContactBase, but required in UserDbo)
	u = createTestUserDbo()
	u.Type = briefs4contactus.ContactTypeLocation
	u.ParentID = "p1"
	u.Gender = ""
	if err := u.Validate(); err == nil || !strings.Contains(err.Error(), "gender") {
		t.Fatalf("expected required gender error in UserDbo line 196, got %v", err)
	}

	// Created.Validate fails
	u = createTestUserDbo()
	u.Created.Client.HostOrApp = ""
	if err := u.Validate(); err == nil {
		t.Fatal("expected error on invalid Created")
	}

	// WithBotUserIDs.Validate fails
	u = createTestUserDbo()
	u.BotUserIDs = []string{""}
	if err := u.Validate(); err == nil {
		t.Fatal("expected error on invalid BotUserIDs")
	}

	// WithWallet.Validate fails
	u = createTestUserDbo()
	u.Wallet = map[string]dbo4wallet.WalletItem{
		"USD": {Balance: -1},
	}
	if err := u.Validate(); err == nil {
		t.Fatal("expected error on invalid Wallet")
	}

	// validateEmails branches:
	// Email has leading/trailing spaces
	u = createTestUserDbo()
	u.Email = " test@example.com "
	if err := u.Validate(); err == nil || !strings.Contains(err.Error(), "leading or closing spaces") {
		t.Fatalf("expected spaces error, got %v", err)
	}

	// Email contains space
	u = createTestUserDbo()
	u.Email = "test @example.com"
	if err := u.Validate(); err == nil || !strings.Contains(err.Error(), "contains space") {
		t.Fatalf("expected space error, got %v", err)
	}

	// Email not parseable
	u = createTestUserDbo()
	u.Email = "notanemail"
	if err := u.Validate(); err == nil {
		t.Fatal("expected error on unparseable email")
	}

	// Email != "" but len(Emails) == 0
	u = createTestUserDbo()
	u.Email = "test@example.com"
	u.Emails = nil
	if err := u.Validate(); err == nil || !strings.Contains(err.Error(), "emails' are empty") {
		t.Fatalf("expected emails empty error, got %v", err)
	}

	// Email not in Emails
	u = createTestUserDbo()
	u.Email = "test@example.com"
	u.Emails = map[string]*with.CommunicationChannelProps{
		"other@example.com": {
			CreatedFields: with.CreatedFields{
				CreatedAtField: with.CreatedAtField{CreatedAt: time.Now()},
				CreatedByField: with.CreatedByField{CreatedBy: "u1"},
			},
		},
	}
	if err := u.Validate(); err == nil || !strings.Contains(err.Error(), "not in 'emails' field") {
		t.Fatalf("expected primary email not in emails error, got %v", err)
	}

	// validateSpaces branches:
	// spaceID in map is empty
	u = createTestUserDbo()
	u.Spaces = map[string]*UserSpaceBrief{
		"": {Type: coretypes.SpaceTypePersonal, Roles: []string{const4contactus.SpaceMemberRoleOwner}},
	}
	u.SpaceIDs = []string{""}
	if err := u.Validate(); err == nil || !strings.Contains(err.Error(), "empty id") {
		t.Fatalf("expected empty id error, got %v", err)
	}

	// spaceID in map not in SpaceIDs
	u = createTestUserDbo()
	u.Spaces = map[string]*UserSpaceBrief{
		"s1": {Type: coretypes.SpaceTypePersonal, Roles: []string{const4contactus.SpaceMemberRoleOwner}},
	}
	u.SpaceIDs = []string{"s2"}
	if err := u.Validate(); err == nil || !strings.Contains(err.Error(), "missing space ContactID") {
		t.Fatalf("expected missing space error, got %v", err)
	}

	// space in map fails validation
	u = createTestUserDbo()
	u.Spaces = map[string]*UserSpaceBrief{
		"s1": {Type: "invalid_type"},
	}
	u.SpaceIDs = []string{"s1"}
	if err := u.Validate(); err == nil {
		t.Fatal("expected error on invalid space")
	}
}

func TestUserSpaceBrief_ValidationBranches(t *testing.T) {
	// GroupKind validation error
	b := &UserSpaceBrief{
		UserContactID: "c1",
		Type:          coretypes.SpaceTypePersonal,
		GroupKind:     "invalid_kind_for_personal",
		Roles:         []string{const4contactus.SpaceMemberRoleOwner},
	}
	if err := b.Validate(); err == nil {
		t.Fatal("expected error on invalid GroupKind for personal space")
	}

	// Unknown role error via seam
	prevRoleFunc := isKnownSpaceMemberRole
	defer func() { isKnownSpaceMemberRole = prevRoleFunc }()
	isKnownSpaceMemberRole = func(role const4contactus.SpaceMemberRole, spaceRoles []const4contactus.SpaceMemberRole) bool {
		return false
	}
	b = &UserSpaceBrief{
		UserContactID: "c1",
		Type:          coretypes.SpaceTypePersonal,
		Roles:         []string{const4contactus.SpaceMemberRoleOwner},
	}
	if err := b.Validate(); err == nil || !strings.Contains(err.Error(), "unknown role") {
		t.Fatalf("expected unknown role error, got %v", err)
	}
}

func TestUserDbo_ValidateEmails_Direct(t *testing.T) {
	u := createTestUserDbo()
	u.Email = "test@example.com"
	u.Emails = map[string]*with.CommunicationChannelProps{
		"test@example.com": {
			CreatedFields: with.CreatedFields{
				CreatedAtField: with.CreatedAtField{CreatedAt: time.Now()},
				CreatedByField: with.CreatedByField{CreatedBy: "u1"},
			},
		},
	}
	if err := u.validateEmails(); err != nil {
		t.Fatalf("expected nil error, got %v", err)
	}

	// Invalid emailProps inside validateEmails
	u.Emails = map[string]*with.CommunicationChannelProps{
		"test@example.com": {}, // missing CreatedAt
	}
	if err := u.validateEmails(); err == nil {
		t.Fatal("expected error on invalid emailProps in validateEmails")
	}
}

