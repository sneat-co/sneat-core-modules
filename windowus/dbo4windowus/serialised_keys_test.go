package dbo4windowus

import (
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/sneat-co/sneat-go-core/models/dbmodels"
)

// firestoreKeys walks a struct type the way the Firestore client does --
// following embedded structs into the SAME document level -- and returns every
// key name that would appear in the serialised document.
//
// It exists so the read-gate invariant below is asserted by ENUMERATION rather
// than by checking two field names. Checking names only catches the mixin
// somebody already thought of; enumeration catches the next one too.
func firestoreKeys(t *testing.T, typ reflect.Type) []string {
	t.Helper()
	for typ.Kind() == reflect.Pointer {
		typ = typ.Elem()
	}
	if typ.Kind() != reflect.Struct {
		t.Fatalf("firestoreKeys: %s is not a struct", typ)
	}
	var keys []string
	for i := 0; i < typ.NumField(); i++ {
		field := typ.Field(i)
		if !field.IsExported() {
			continue
		}
		tag := field.Tag.Get("firestore")
		name, _, _ := strings.Cut(tag, ",")
		if name == "-" {
			continue
		}
		if field.Anonymous && name == "" {
			// An embedded struct with no firestore name is flattened into the
			// parent document -- which is exactly how dbmodels.WithUserIDs
			// would smuggle a `userIDs` array onto this record.
			keys = append(keys, firestoreKeys(t, field.Type)...)
			continue
		}
		if name == "" {
			name = field.Name
		}
		keys = append(keys, name)
	}
	sort.Strings(keys)
	return keys
}

func assertKeys(t *testing.T, typ reflect.Type, want []string) {
	t.Helper()
	got := firestoreKeys(t, typ)
	sort.Strings(want)
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("serialised keys of %s:\n got: %v\nwant: %v", typ, got, want)
	}
}

// TestWindowDboSerialisedKeys is THE read-gate invariant of the window model,
// stated as an executable enumeration.
//
// firestore.rules grants a read on a document in /spaces/** through
// isUserListedOnDoc() (the document's OWN `userIDs` array contains the caller)
// or isSpaceMember() (the caller is in spaces/{S}.userIDs); the catch-all
// /{document=**} additionally grants through sharesSpaceWithUser() (the
// document's OWN `spaceIDs` intersects users/{uid}.spaceIDs).
//
// A window holder is deliberately NOT a member of the host Space, so both
// membership disjuncts are shut for them. The two that remain are properties of
// the RECORD ITSELF, and a `userIDs: [holderUID]` array -- the idiomatic thing
// to reach for on a record that stores a holder carrying a userID -- would hand
// the holder the very document that governs what they may see.
//
// So: the serialised Window record carries neither `spaceIDs` nor `userIDs`,
// and embeds neither dbmodels.WithSpaceIDs nor dbmodels.WithUserIDs. Asserted
// by enumerating every key against an expected set, so the next embedded mixin
// is caught as well.
func TestWindowDboSerialisedKeys(t *testing.T) {
	assertKeys(t, reflect.TypeOf(WindowDbo{}), []string{
		"hostSpaceID",
		"subjectContactID",
		"holderContactID",
		"holderUserID",
		"relation",
		"homeSpaceID",
		"scope",
		"status",
		"grantedAt",
		"grantedBy",
		"expiresAt",
	})
}

func TestWindowDboCarriesNeitherReadGateArray(t *testing.T) {
	for _, forbidden := range []string{"spaceIDs", "userIDs"} {
		for _, key := range firestoreKeys(t, reflect.TypeOf(WindowDbo{})) {
			if key == forbidden {
				t.Fatalf("WindowDbo serialises %q, which reopens a Firestore read gate for the holder", forbidden)
			}
		}
	}
}

// assertNoReadGateMixin closes the same hole from the TYPE side: an embedded
// mixin that later gains a firestore name, or is renamed, must still be refused.
// It is the belt to the enumeration's braces.
func assertNoReadGateMixin(t *testing.T, typ reflect.Type) {
	t.Helper()
	forbidden := map[reflect.Type]string{
		reflect.TypeOf(dbmodels.WithSpaceIDs{}): "dbmodels.WithSpaceIDs",
		reflect.TypeOf(dbmodels.WithUserIDs{}):  "dbmodels.WithUserIDs",
	}
	var walk func(reflect.Type)
	walk = func(t2 reflect.Type) {
		for t2.Kind() == reflect.Pointer {
			t2 = t2.Elem()
		}
		if t2.Kind() != reflect.Struct {
			return
		}
		for i := 0; i < t2.NumField(); i++ {
			field := t2.Field(i)
			if name, isForbidden := forbidden[field.Type]; isForbidden {
				t.Fatalf("%s embeds %s", typ, name)
			}
			if field.Anonymous {
				walk(field.Type)
			}
		}
	}
	walk(typ)
}

func TestWindowDboEmbedsNeitherReadGateMixin(t *testing.T) {
	assertNoReadGateMixin(t, reflect.TypeOf(WindowDbo{}))
}

// The mixin walk applies to ALL THREE record types, not just the one the
// invariant is named for. The per-subject document is the most sensitive
// document this module defines, and the mirror is the one that lives in a Space
// other people can read.
func TestSubjectStateDboEmbedsNeitherReadGateMixin(t *testing.T) {
	assertNoReadGateMixin(t, reflect.TypeOf(SubjectStateDbo{}))
}

func TestWindowGrantMirrorDboEmbedsNeitherReadGateMixin(t *testing.T) {
	assertNoReadGateMixin(t, reflect.TypeOf(WindowGrantMirrorDbo{}))
}

// TestSubjectStateDboSerialisedKeys pins the per-subject document too: it is a
// statement about a child and is even more sensitive than a window record.
func TestSubjectStateDboSerialisedKeys(t *testing.T) {
	assertKeys(t, reflect.TypeOf(SubjectStateDbo{}), []string{
		"hostSpaceID",
		"subjectContactID",
		"createdAt",
		"createdBy",
	})
}

func TestSubjectStateDboCarriesNeitherReadGateArray(t *testing.T) {
	for _, forbidden := range []string{"spaceIDs", "userIDs"} {
		for _, key := range firestoreKeys(t, reflect.TypeOf(SubjectStateDbo{})) {
			if key == forbidden {
				t.Fatalf("SubjectStateDbo serialises %q", forbidden)
			}
		}
	}
}

// TestWindowGrantMirrorDboSerialisedKeys pins the mirror as well. The mirror IS
// meant to be readable -- by members of the home Space, through the ordinary
// space-membership grant. It still carries neither read-gate array: the
// membership grant is sufficient, and an array would extend the read beyond the
// home Space for nothing.
func TestWindowGrantMirrorDboSerialisedKeys(t *testing.T) {
	assertKeys(t, reflect.TypeOf(WindowGrantMirrorDbo{}), []string{
		"windowID",
		"hostSpaceID",
		"hostSpaceTitle",
		"subjectTitle",
		"relation",
		"scope",
		"status",
		"holderUserID",
		"suppressed",
		"updatedAt",
	})
}

func TestWindowGrantMirrorDboCarriesNeitherReadGateArray(t *testing.T) {
	for _, forbidden := range []string{"spaceIDs", "userIDs"} {
		for _, key := range firestoreKeys(t, reflect.TypeOf(WindowGrantMirrorDbo{})) {
			if key == forbidden {
				t.Fatalf("WindowGrantMirrorDbo serialises %q", forbidden)
			}
		}
	}
}
