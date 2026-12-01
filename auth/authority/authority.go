// Copyright 2026 Sneat.app

// Package authority separates native sign-in identity from new product authority.
// It installs no routes and performs no legacy account recovery or transfer.
package authority

import (
	"context"
	"crypto/sha256"
	"encoding/base32"
	"encoding/binary"
	"encoding/hex"
	jsonv1 "encoding/json"
	"encoding/json/v2"
	"errors"
	"io"
	"reflect"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatauth"
	"github.com/strongo/strongoapp/with"
)

var (
	projectPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{4,28}[a-z0-9]$`)
	ErrDenied      = errors.New("product authority refused")
	ErrUnavailable = errors.New("product authority unavailable")
)

// NativeIdentity is populated only by the trusted, revocation-aware host SDK
// verifier. Current providerData, decoded claims and request DTOs are not proof.
type NativeIdentity struct {
	FirebaseProject string    `json:"firebaseProject" firestore:"firebaseProject"`
	FirebaseTenant  string    `json:"firebaseTenant" firestore:"firebaseTenant"`
	FirebaseUID     string    `json:"firebaseUID" firestore:"firebaseUID"`
	Provider        string    `json:"provider" firestore:"provider"`
	Subject         string    `json:"subject" firestore:"subject"`
	AuthTime        time.Time `json:"authTime" firestore:"authTime"`
	IssuedAt        time.Time `json:"issuedAt" firestore:"issuedAt"`
	ExpiresAt       time.Time `json:"expiresAt" firestore:"expiresAt"`
}

// NativeVerifier owns real signature, issuer/audience, native-provider and
// disabled/revoked checks. Functional fixture implementations are not production
// verifiers. No constructor in this package supplies a permissive default.
type NativeVerifier interface {
	VerifyNativeIdentity(context.Context, string) (NativeIdentity, error)
}

// Config is trusted composition, never an HTTP request. AuthorityRealm is the
// canonical product-delegation issuer, separately bound to FirebaseProject.
type Config struct {
	AuthorityRealm, FirebaseProject string
	DB                              dal.DB
	Verifier                        NativeVerifier
	Entropy                         io.Reader
	Now                             func() time.Time
}

type Service struct{ config Config }

// VerifiedAuthority cannot be assembled from caller-supplied public fields.
// Its authentication UID remains separate from the product authority ID.
type VerifiedAuthority struct {
	owner    *Service
	native   NativeIdentity
	bound    binding
	original context.Context
}

func (a VerifiedAuthority) AuthorityID() string { return a.bound.AuthorityID }
func (a VerifiedAuthority) NativeUID() string   { return a.native.FirebaseUID }
func (a VerifiedAuthority) BindingID() string   { return a.bound.BindingID }
func (a VerifiedAuthority) Revision() int64     { return a.bound.Revision }
func (a VerifiedAuthority) ValidUntil() time.Time {
	if a.owner == nil || a.original == nil {
		return time.Time{}
	}
	until := minTime(a.native.AuthTime.Add(5*time.Minute), a.native.ExpiresAt)
	if deadline, ok := a.original.Deadline(); ok {
		until = minTime(until, deadline)
	}
	return until
}

// New validates without native verification, database I/O or route activation.
func New(config Config) (*Service, error) {
	if !projectPattern.MatchString(config.FirebaseProject) || sneatauth.ValidateProductDelegationRealm(config.AuthorityRealm, config.FirebaseProject, "") != nil ||
		nilPort(config.DB) || nilPort(config.Verifier) || nilPort(config.Entropy) || config.Now == nil {
		return nil, ErrDenied
	}
	return &Service{config: config}, nil
}

type binding struct {
	Version         int       `json:"version" firestore:"version"`
	AuthorityRealm  string    `json:"authorityRealm" firestore:"authorityRealm"`
	FirebaseProject string    `json:"firebaseProject" firestore:"firebaseProject"`
	FirebaseTenant  string    `json:"firebaseTenant" firestore:"firebaseTenant"`
	Provider        string    `json:"provider" firestore:"provider"`
	Subject         string    `json:"subject" firestore:"subject"`
	AuthorityID     string    `json:"authorityId" firestore:"authorityId"`
	BindingID       string    `json:"bindingId" firestore:"bindingId"`
	Revision        int64     `json:"revision" firestore:"revision"`
	CreatedAt       time.Time `json:"createdAt" firestore:"createdAt"`
	Status          string    `json:"status" firestore:"status"`
	WitnessID       string    `json:"witnessId" firestore:"witnessId"`
	WitnessSHA256   string    `json:"witnessSHA256" firestore:"witnessSHA256"`
}

type reverseClaim struct {
	Version   int    `json:"version" firestore:"version"`
	Key       string `json:"key" firestore:"key"`
	BindingID string `json:"bindingId" firestore:"bindingId"`
	WitnessID string `json:"witnessId" firestore:"witnessId"`
}

type witness struct {
	Version int            `json:"version" firestore:"version"`
	Purpose string         `json:"purpose" firestore:"purpose"`
	Binding binding        `json:"binding" firestore:"binding"`
	Native  NativeIdentity `json:"native" firestore:"native"`
}

// Enroll creates a new product principal with no inherited email, accounts,
// membership, roles, capabilities or Space. It never reads users/nativeUID.
// An ambiguous commit can be retried: the subject's existing binding wins.
func (s *Service) Enroll(ctx context.Context, bearer string) (VerifiedAuthority, error) {
	native, err := s.verify(ctx, bearer)
	if err != nil {
		return VerifiedAuthority{}, err
	}
	var entropy [96]byte
	if _, err = io.ReadFull(s.config.Entropy, entropy[:]); err != nil {
		return VerifiedAuthority{}, ErrUnavailable
	}
	id := func(prefix string, b []byte) string {
		return prefix + strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b))
	}
	b := binding{Version: 1, AuthorityRealm: s.config.AuthorityRealm, FirebaseProject: s.config.FirebaseProject,
		Provider: "google.com", Subject: native.Subject, AuthorityID: id("da1_", entropy[:32]), BindingID: id("ab1_", entropy[32:64]),
		Revision: 1, CreatedAt: s.config.Now().Truncate(time.Microsecond).UTC(), Status: "active", WitnessID: id("aw1_", entropy[64:])}
	if b.AuthorityID == native.FirebaseUID {
		return VerifiedAuthority{}, ErrDenied
	}
	w := witness{Version: 1, Purpose: "new-authority-no-inheritance", Binding: b, Native: native}
	encoded, err := json.Marshal(w, jsonv1.DefaultOptionsV1(), json.Deterministic(true))
	if err != nil {
		return VerifiedAuthority{}, ErrDenied
	}
	digest := sha256.Sum256(encoded)
	b.WitnessSHA256 = hex.EncodeToString(digest[:])
	key := s.bindingID(native.Subject)
	var result VerifiedAuthority
	err = s.config.DB.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		result = VerifiedAuthority{} // Retry cannot retain a prior callback's authority.
		var current binding
		getErr := tx.Get(txCtx, newRecord(authKey("authorityBindings", key), &current))
		if getErr == nil {
			result, getErr = s.resolveInSession(txCtx, tx, native)
			return getErr
		}
		if !record.IsNotFound(getErr) {
			return ErrUnavailable
		}
		user := minimalUser(b.AuthorityID, b.CreatedAt)
		for _, candidate := range []*record.Key{user.Key, authKey("authorityPrincipals", b.AuthorityID), authKey("authorityWitnesses", b.WitnessID)} {
			if exists, existsErr := tx.Exists(txCtx, candidate); existsErr != nil {
				return ErrUnavailable
			} else if exists {
				return ErrDenied
			}
		}
		if !s.validNative(txCtx, native) || user.Data.Validate() != nil {
			return ErrDenied
		}
		claim := reverseClaim{Version: 1, Key: key, BindingID: b.BindingID, WitnessID: b.WitnessID}
		for _, rec := range []record.Record{newRecord(authKey("authorityBindings", key), &b),
			newRecord(authKey("authorityPrincipals", b.AuthorityID), &claim), newRecord(authKey("authorityWitnesses", b.WitnessID), &w), user.Record} {
			if insertErr := tx.Insert(txCtx, rec); insertErr != nil {
				return ErrUnavailable
			}
		}
		result = VerifiedAuthority{owner: s, native: native, bound: b}
		return nil
	})
	if err != nil {
		return VerifiedAuthority{}, closedError(err)
	}
	if !s.validNative(ctx, native) {
		return VerifiedAuthority{}, ErrDenied
	}
	result.original = ctx
	return result, nil
}

// Resolve verifies a fresh native sign-in and reads its exact current binding.
// Unknown subjects never fall back to Firebase UID or create a user on read.
func (s *Service) Resolve(ctx context.Context, bearer string) (VerifiedAuthority, error) {
	native, err := s.verify(ctx, bearer)
	if err != nil {
		return VerifiedAuthority{}, err
	}
	var result VerifiedAuthority
	err = s.config.DB.RunReadonlyTransaction(ctx, func(txCtx context.Context, tx dal.ReadTransaction) error {
		result, err = s.resolveInSession(txCtx, tx, native)
		return err
	})
	if err != nil {
		return VerifiedAuthority{}, closedError(err)
	}
	if !s.validNative(ctx, native) {
		return VerifiedAuthority{}, ErrDenied
	}
	result.original = ctx
	return result, nil
}

// VerifyInSession fences a domain mutation using that mutation's own read
// session. Never perform native SDK/network I/O while holding a transaction.
func (s *Service) VerifyInSession(ctx context.Context, reader dal.ReadSession, actor VerifiedAuthority) error {
	if s == nil || actor.owner != s || actor.original == nil || actor.original.Err() != nil || nilPort(reader) || !s.validNative(ctx, actor.native) || !s.config.Now().Before(actor.ValidUntil()) {
		return ErrDenied
	}
	current, err := s.resolveInSession(ctx, reader, actor.native)
	if err != nil {
		return err
	}
	if current.bound != actor.bound || actor.original.Err() != nil || !s.config.Now().Before(actor.ValidUntil()) {
		return ErrDenied
	}
	return nil
}

// InviteGate binds both configured realms within the existing 64-byte grammar.
func (s *Service) InviteGate() string {
	if s == nil {
		return ""
	}
	digest := tupleDigest("DataTug-authority-invite-gate", s.config.AuthorityRealm, s.config.FirebaseProject, "")
	return "da1." + strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(digest[:]))
}

func (s *Service) verify(ctx context.Context, bearer string) (NativeIdentity, error) {
	if s == nil || ctx == nil || ctx.Err() != nil || len(bearer) == 0 || len(bearer) > 16384 || strings.TrimSpace(bearer) != bearer ||
		strings.HasPrefix(strings.ToLower(bearer), "pd") || strings.Count(bearer, ".") != 2 {
		return NativeIdentity{}, ErrDenied
	}
	native, err := s.config.Verifier.VerifyNativeIdentity(ctx, bearer)
	if err != nil || !s.validNative(ctx, native) {
		return NativeIdentity{}, ErrDenied
	}
	native.AuthTime = native.AuthTime.Truncate(time.Microsecond).UTC()
	native.IssuedAt = native.IssuedAt.Truncate(time.Microsecond).UTC()
	native.ExpiresAt = native.ExpiresAt.Truncate(time.Microsecond).UTC()
	return native, nil
}

func (s *Service) validNative(ctx context.Context, n NativeIdentity) bool {
	if ctx == nil || ctx.Err() != nil {
		return false
	}
	return validNativeAt(s.config.FirebaseProject, n, s.config.Now())
}

func validNativeAt(project string, n NativeIdentity, now time.Time) bool {
	return n.FirebaseProject == project && n.FirebaseTenant == "" && canonical(n.FirebaseUID) && canonical(n.Subject) &&
		n.Provider == "google.com" && !n.AuthTime.IsZero() && !n.IssuedAt.Before(n.AuthTime) && !now.Before(n.IssuedAt) &&
		now.Before(n.ExpiresAt) && n.ExpiresAt.Sub(n.IssuedAt) <= time.Hour && now.Before(n.AuthTime.Add(5*time.Minute))
}

func (s *Service) resolveInSession(ctx context.Context, reader dal.ReadSession, native NativeIdentity) (VerifiedAuthority, error) {
	b, err := s.loadBindingInSession(ctx, reader, s.bindingID(native.Subject))
	if err != nil {
		return VerifiedAuthority{}, err
	}
	if b.Subject != native.Subject || b.AuthorityID == native.FirebaseUID || !s.validNative(ctx, native) {
		return VerifiedAuthority{}, ErrDenied
	}
	return VerifiedAuthority{owner: s, native: native, bound: b}, nil
}

func (s *Service) loadBindingInSession(ctx context.Context, reader dal.ReadSession, key string) (binding, error) {
	var b binding
	if err := reader.Get(ctx, newRecord(authKey("authorityBindings", key), &b)); err != nil {
		return binding{}, readError(err)
	}
	if b.Version != 1 || b.AuthorityRealm != s.config.AuthorityRealm || b.FirebaseProject != s.config.FirebaseProject || b.FirebaseTenant != "" ||
		b.Provider != "google.com" || !canonical(b.Subject) || key != s.bindingID(b.Subject) || !randomID(b.AuthorityID, "da1_") || !randomID(b.BindingID, "ab1_") ||
		!randomID(b.WitnessID, "aw1_") || b.Revision <= 0 || b.Status != "active" || b.CreatedAt.IsZero() || b.CreatedAt.After(s.config.Now()) ||
		!sneatauth.ValidProductDelegationDigest(b.WitnessSHA256) {
		return binding{}, ErrDenied
	}
	var claim reverseClaim
	var w witness
	user := dbo4userus.NewUserEntry(b.AuthorityID)
	for _, rec := range []record.Record{newRecord(authKey("authorityPrincipals", b.AuthorityID), &claim),
		newRecord(authKey("authorityWitnesses", b.WitnessID), &w), user.Record} {
		if err := reader.Get(ctx, rec); err != nil {
			return binding{}, readError(err)
		}
	}
	encoded, marshalErr := json.Marshal(w, jsonv1.DefaultOptionsV1(), json.Deterministic(true))
	if marshalErr != nil {
		return binding{}, ErrDenied
	}
	digest := sha256.Sum256(encoded)
	witnessBinding := b
	witnessBinding.WitnessSHA256 = ""
	// Current status/revision may advance only in a separately authorized flow;
	// this initial enrollment reader deliberately accepts the original version.
	if claim != (reverseClaim{1, key, b.BindingID, b.WitnessID}) || w.Version != 1 || w.Purpose != "new-authority-no-inheritance" ||
		w.Binding != witnessBinding || w.Native.Subject != b.Subject || b.AuthorityID == w.Native.FirebaseUID || !validNativeAt(s.config.FirebaseProject, w.Native, b.CreatedAt) || hex.EncodeToString(digest[:]) != b.WitnessSHA256 ||
		user.Data.Validate() != nil || user.Data.Status != dbmodels.StatusActive || user.Data.MergedIntoUserID != "" || ctx.Err() != nil {
		return binding{}, ErrDenied
	}
	return b, nil
}

func (s *Service) bindingID(subject string) string {
	d := tupleDigest("DataTug-authority-binding", s.config.AuthorityRealm, s.config.FirebaseProject, "", "google.com", subject)
	return hex.EncodeToString(d[:])
}

func tupleDigest(domain string, values ...string) [32]byte {
	b := []byte(domain + "\x00v1\x00")
	for _, v := range values {
		b = binary.BigEndian.AppendUint32(b, uint32(len(v)))
		b = append(b, v...)
	}
	return sha256.Sum256(b)
}

func minimalUser(id string, now time.Time) dbo4userus.UserEntry {
	u := dbo4userus.NewUserEntry(id)
	u.Data.Title, u.Data.Status, u.Data.Type = "DataTug member", dbmodels.StatusActive, "person"
	u.Data.CountryID, u.Data.Gender, u.Data.AgeGroup = with.UnknownCountryID, "unknown", "unknown"
	u.Data.CreatedAt, u.Data.CreatedBy = now, id
	u.Data.Created.Client.HostOrApp = "datatug@authority"
	return u
}

func authKey(collection, id string) *record.Key {
	return record.NewKeyWithParentAndID(record.NewKeyWithID("ext", "auth"), collection, id)
}

func newRecord(key *record.Key, data any) record.Record {
	r := record.NewRecordWithData(key, data)
	r.SetError(nil)
	return r
}

func canonical(v string) bool {
	return v != "" && len(v) <= 256 && utf8.ValidString(v) && strings.IndexFunc(v, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) }) < 0
}

func randomID(v, prefix string) bool {
	if len(v) != len(prefix)+52 || !strings.HasPrefix(v, prefix) {
		return false
	}
	b, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(strings.ToUpper(v[len(prefix):]))
	return err == nil && len(b) == 32 && prefix+strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b)) == v
}

func nilPort(v any) bool {
	if v == nil {
		return true
	}
	switch reflect.ValueOf(v).Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return reflect.ValueOf(v).IsNil()
	default:
		return false
	}
}

func readError(err error) error {
	if record.IsNotFound(err) {
		return ErrDenied
	}
	return ErrUnavailable
}

func closedError(err error) error {
	if errors.Is(err, ErrDenied) {
		return ErrDenied
	}
	return ErrUnavailable
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}
