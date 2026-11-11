// Copyright 2026 Sneat.app

package dal4sso

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/auth/accountguard"
	"github.com/sneat-co/sneat-core-modules/auth/sso/const4sso"
	"github.com/sneat-co/sneat-core-modules/auth/sso/dbo4sso"
	"github.com/sneat-co/sneat-core-modules/auth/sso/facade4sso"
	"github.com/sneat-co/sneat-core-modules/auth/sso/oidc4sso"
	"github.com/sneat-co/sneat-core-modules/auth/sso/saml4sso"
	"github.com/sneat-co/sneat-core-modules/auth/sso/secret4sso"
	"github.com/sneat-co/sneat-go-core/sneatauth"
)

var initDalSSOPolicyOnce sync.Once

func ensureDalSSOTestPolicy(t *testing.T) {
	t.Helper()
	var installErr error
	initDalSSOPolicyOnce.Do(func() {
		p, err := sneatauth.NewReservedExternalUIDPolicy([]string{
			"reserved-store-uid",
			"reserved-stored-uid",
		})
		if err != nil {
			installErr = err
			return
		}
		installErr = accountguard.InstallPolicy(p)
	})
	if installErr != nil {
		t.Fatalf("failed to install test policy: %v", installErr)
	}
}

// countedDB wraps dal.DB to monitor transactional calls and mutations.
type countedDB struct {
	dal.DB
	txCount      int
	lastGetCount int
	lastSetCount int
}

func (c *countedDB) RunReadwriteTransaction(ctx context.Context, f func(ctx context.Context, tx dal.ReadwriteTransaction) error, options ...dal.TransactionOption) error {
	c.txCount++
	return c.DB.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		ctxWrapper := &countedTx{ReadwriteTransaction: tx}
		err := f(ctx, ctxWrapper)
		c.lastGetCount = ctxWrapper.getCount
		c.lastSetCount = ctxWrapper.setCount
		return err
	}, options...)
}

type countedTx struct {
	dal.ReadwriteTransaction
	getCount int
	setCount int
}

func (t *countedTx) Get(ctx context.Context, record record.Record) error {
	t.getCount++
	return t.ReadwriteTransaction.Get(ctx, record)
}

func (t *countedTx) Set(ctx context.Context, record record.Record) error {
	t.setCount++
	return t.ReadwriteTransaction.Set(ctx, record)
}

func (t *countedTx) Insert(ctx context.Context, record record.Record, opts ...dal.InsertOption) error {
	t.setCount++
	return t.ReadwriteTransaction.Insert(ctx, record, opts...)
}

func (t *countedTx) Delete(ctx context.Context, key *record.Key) error {
	t.setCount++
	return t.ReadwriteTransaction.Delete(ctx, key)
}

var errSimulatedSSOAbort = errors.New("simulated retryable rollback: abort attempt 1")

type retryingSSODB struct {
	dal.DB
	attempts           int
	attempt1Reads      int
	attempt1Writes     int
	attempt2Reads      int
	attempt2Writes     int
	beforeRetryInspect func() error
	onRetry            func()
}

func (r *retryingSSODB) RunReadwriteTransaction(ctx context.Context, f func(ctx context.Context, tx dal.ReadwriteTransaction) error, options ...dal.TransactionOption) error {
	r.attempts++
	// Attempt 1: run callback, count reads/writes, abort to model rollback / no committed first-attempt effects
	var attempt1Err error
	abortErr := r.DB.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		cTx := &countedTx{ReadwriteTransaction: tx}
		attempt1Err = f(ctx, cTx)
		r.attempt1Reads = cTx.getCount
		r.attempt1Writes = cTx.setCount
		if attempt1Err != nil {
			return attempt1Err
		}
		return errSimulatedSSOAbort
	})
	if attempt1Err != nil {
		return fmt.Errorf("attempt 1 callback unexpectedly failed: %w", attempt1Err)
	}
	if r.attempt1Writes == 0 {
		return errors.New("attempt 1 staged 0 writes")
	}
	if !errors.Is(abortErr, errSimulatedSSOAbort) {
		return fmt.Errorf("expected transaction abort error, got: %w", abortErr)
	}

	// Inspect unchanged storage immediately after abort and BEFORE concurrent mutation
	if r.beforeRetryInspect != nil {
		if err := r.beforeRetryInspect(); err != nil {
			return fmt.Errorf("before-retry storage check failed: %w", err)
		}
	}

	// Mutate stored state before attempt 2
	if r.onRetry != nil {
		r.onRetry()
	}

	// Attempt 2:
	r.attempts++
	return r.DB.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		cTx := &countedTx{ReadwriteTransaction: tx}
		err := f(ctx, cTx)
		r.attempt2Reads = cTx.getCount
		r.attempt2Writes = cTx.setCount
		return err
	}, options...)
}

func TestStore_LinkExternalIdentity_AccountGuard(t *testing.T) {
	ensureDalSSOTestPolicy(t)
	ctx := context.Background()
	baseDB := protectedStoreDB(t)
	cDB := &countedDB{DB: baseDB}
	store, err := NewStore(cDB)
	if err != nil {
		t.Fatalf("failed to create store: %v", err)
	}
	now := time.Now().UTC()

	t.Run("input_reserved_uid_rejected_before_db_transaction", func(t *testing.T) {
		cDB.txCount = 0
		identity := dbo4sso.ExternalIdentity{
			Key: "test-key-reserved", Provider: const4sso.ProtocolOIDC, Issuer: "https://idp.test",
			Subject: "subject-1", UserID: "reserved-store-uid", SpaceIDs: []string{"space_1"},
			EmailAtLinkTime: "user@idp.test", LinkedAt: now,
		}
		err := store.LinkExternalIdentity(ctx, identity)
		if !errors.Is(err, sneatauth.ErrReservedExternalUID) {
			t.Fatalf("expected ErrReservedExternalUID, got: %v", err)
		}

		// M4 requirement: known reserved input must cause ZERO transaction calls
		if cDB.txCount != 0 {
			t.Fatalf("expected 0 DB transactions for reserved input, got: %d", cDB.txCount)
		}
	})

	t.Run("stored_reserved_uid_rejected_during_relink_with_ordinary_input", func(t *testing.T) {
		// Seed DB directly with an existing identity whose stored UserID is reserved
		key := identityKey("existing-reserved-key")
		rawIdentity := dbo4sso.ExternalIdentity{
			Key: "existing-reserved-key", Provider: const4sso.ProtocolOIDC, Issuer: "https://idp.test",
			Subject: "subject-2", UserID: "reserved-stored-uid", SpaceIDs: []string{"space_1"},
			EmailAtLinkTime: "stored@idp.test", LinkedAt: now,
		}
		if insertErr := insertUnique(ctx, baseDB, key, &rawIdentity); insertErr != nil {
			t.Fatalf("fixture insert failed: %v", insertErr)
		}

		cDB.txCount = 0
		cDB.lastGetCount = 0
		cDB.lastSetCount = 0

		// M5 requirement: request must use an ORDINARY, unreserved input UID
		ordinaryIdentity := dbo4sso.ExternalIdentity{
			Key: "existing-reserved-key", Provider: const4sso.ProtocolOIDC, Issuer: "https://idp.test",
			Subject: "subject-2", UserID: "ordinary-allowed-user", SpaceIDs: []string{"space_2"},
			EmailAtLinkTime: "stored@idp.test", LinkedAt: now,
		}

		err := store.LinkExternalIdentity(ctx, ordinaryIdentity)
		if !errors.Is(err, sneatauth.ErrReservedExternalUID) {
			t.Fatalf("expected ErrReservedExternalUID when stored record has reserved UID, got: %v", err)
		}

		// Verify read occurred inside the transaction, and zero writes occurred
		if cDB.txCount == 0 {
			t.Fatalf("expected transaction to execute for ordinary input UID")
		}
		if cDB.lastGetCount == 0 {
			t.Fatalf("expected stored record read to occur before rejection")
		}
		if cDB.lastSetCount != 0 {
			t.Fatalf("expected 0 writes following rejection, got: %d", cDB.lastSetCount)
		}
	})

	t.Run("owning_retry_with_changed_stored_uid_fails_with_reserved_error", func(t *testing.T) {
		retryBaseDB := protectedStoreDB(t)
		retryStore, err := NewStore(retryBaseDB)
		if err != nil {
			t.Fatalf("failed to create store: %v", err)
		}

		key := identityKey("retry-identity-key")
		rawIdentity := dbo4sso.ExternalIdentity{
			Key: "retry-identity-key", Provider: const4sso.ProtocolOIDC, Issuer: "https://idp.test",
			Subject: "subject-retry", UserID: "ordinary-allowed-user", SpaceIDs: []string{"space_1"},
			EmailAtLinkTime: "retry@idp.test", LinkedAt: now,
		}
		if insertErr := insertUnique(ctx, retryBaseDB, key, &rawIdentity); insertErr != nil {
			t.Fatalf("fixture insert failed: %v", insertErr)
		}

		retryingDB := &retryingSSODB{
			DB: retryBaseDB,
			beforeRetryInspect: func() error {
				// Verify attempt 1 was rolled back BEFORE onRetry mutation:
				// space_2 was NOT added to the stored identity
				rec, err := retryStore.GetExternalIdentity(ctx, "retry-identity-key")
				if err != nil {
					return err
				}
				if contains(rec.SpaceIDs, "space_2") {
					return errors.New("space_2 committed prematurely")
				}
				return nil
			},
			onRetry: func() {
				// Mutate stored identity between attempt 1 and attempt 2 (UID-only mutation)
				updateErr := retryBaseDB.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
					existing := new(dbo4sso.ExternalIdentity)
					existingRec := newRecord(key, existing)
					if err := tx.Get(ctx, existingRec); err != nil {
						return err
					}
					existing.UserID = "reserved-stored-uid"
					return tx.Set(ctx, existingRec)
				})
				if updateErr != nil {
					t.Fatalf("update failed: %v", updateErr)
				}
			},
		}
		retryingStore, err := NewStore(retryingDB)
		if err != nil {
			t.Fatalf("failed to create store with retrying DB: %v", err)
		}

		// Input identity has ordinary allowed UserID
		inputIdentity := dbo4sso.ExternalIdentity{
			Key: "retry-identity-key", Provider: const4sso.ProtocolOIDC, Issuer: "https://idp.test",
			Subject: "subject-retry", UserID: "ordinary-allowed-user", SpaceIDs: []string{"space_2"},
			EmailAtLinkTime: "retry@idp.test", LinkedAt: now,
		}

		err = retryingStore.LinkExternalIdentity(ctx, inputIdentity)
		if !errors.Is(err, sneatauth.ErrReservedExternalUID) {
			t.Fatalf("expected ErrReservedExternalUID on attempt 2, got: %v", err)
		}

		if retryingDB.attempts != 2 {
			t.Fatalf("expected 2 transaction attempts, got %d", retryingDB.attempts)
		}
		if retryingDB.attempt1Reads == 0 || retryingDB.attempt2Reads == 0 {
			t.Fatalf("expected reads on both attempts: attempt1=%d, attempt2=%d", retryingDB.attempt1Reads, retryingDB.attempt2Reads)
		}
		if retryingDB.attempt2Writes != 0 {
			t.Fatalf("expected 0 writes on attempt 2, got %d", retryingDB.attempt2Writes)
		}

		// Model rollback: verify first-attempt modifications were NOT committed
		reloaded, err := retryStore.GetExternalIdentity(ctx, "retry-identity-key")
		if err != nil {
			t.Fatalf("failed to reload identity: %v", err)
		}
		if contains(reloaded.SpaceIDs, "space_2") {
			t.Fatalf("space_2 should not be committed after rollback and attempt 2 rejection")
		}
	})
}

func TestStore_ConsumeExchange_AccountGuard(t *testing.T) {
	ensureDalSSOTestPolicy(t)
	ctx := context.Background()
	store, err := NewStore(protectedStoreDB(t))
	if err != nil {
		t.Fatalf("failed to create store: %v", err)
	}
	now := time.Now().UTC()

	t.Run("reserved_user_id_fails_before_delete", func(t *testing.T) {
		codeHash := "code-hash-reserved"
		exchange := dbo4sso.Exchange{
			CodeHash:           codeHash,
			UserID:             "reserved-store-uid",
			SpaceID:            "space_1",
			Issuer:             "https://idp.test",
			Protocol:           const4sso.ProtocolOIDC,
			ConfigVersion:      1,
			BrowserBindingHash: "binding",
			CreatedAt:          now,
			ExpiresAt:          now.Add(time.Minute),
		}
		if err := store.PutExchange(ctx, exchange); err != nil {
			t.Fatalf("PutExchange failed: %v", err)
		}

		_, err := store.ConsumeExchange(ctx, codeHash)
		if !errors.Is(err, sneatauth.ErrReservedExternalUID) {
			t.Fatalf("expected ErrReservedExternalUID, got: %v", err)
		}

		// Verify record was NOT deleted
		rec, checkErr := get[dbo4sso.Exchange](ctx, store.db, exchangeKey(codeHash))
		if checkErr != nil {
			t.Fatalf("expected exchange to still exist in DB after guard rejection, got: %v", checkErr)
		}
		if rec.UserID != "reserved-store-uid" {
			t.Fatalf("expected exchange to match, got %v", rec)
		}
	})

	t.Run("owning_retry_with_changed_stored_uid_fails_with_reserved_error", func(t *testing.T) {
		retryBaseDB := protectedStoreDB(t)
		retryStore, err := NewStore(retryBaseDB)
		if err != nil {
			t.Fatalf("failed to create store: %v", err)
		}

		codeHash := "code-hash-retry"
		exchange := dbo4sso.Exchange{
			CodeHash:           codeHash,
			UserID:             "ordinary-allowed-user",
			SpaceID:            "space_1",
			Issuer:             "https://idp.test",
			Protocol:           const4sso.ProtocolOIDC,
			ConfigVersion:      1,
			BrowserBindingHash: "binding",
			CreatedAt:          now,
			ExpiresAt:          now.Add(time.Minute),
		}
		if err := retryStore.PutExchange(ctx, exchange); err != nil {
			t.Fatalf("PutExchange failed: %v", err)
		}

		retryingDB := &retryingSSODB{
			DB: retryBaseDB,
			beforeRetryInspect: func() error {
				// Verify attempt 1 delete was rolled back BEFORE onRetry mutation:
				// exchange still exists in DB
				_, err := get[dbo4sso.Exchange](ctx, retryStore.db, exchangeKey(codeHash))
				if err != nil {
					return fmt.Errorf("exchange was deleted prematurely: %w", err)
				}
				return nil
			},
			onRetry: func() {
				// Mutate stored exchange between attempts to have reserved UserID (UID-only mutation)
				updateErr := retryBaseDB.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
					existing := new(dbo4sso.Exchange)
					existingRec := newRecord(exchangeKey(codeHash), existing)
					if err := tx.Get(ctx, existingRec); err != nil {
						return err
					}
					existing.UserID = "reserved-stored-uid"
					return tx.Set(ctx, existingRec)
				})
				if updateErr != nil {
					t.Fatalf("update failed: %v", updateErr)
				}
			},
		}
		retryingStore, err := NewStore(retryingDB)
		if err != nil {
			t.Fatalf("failed to create retrying store: %v", err)
		}

		_, err = retryingStore.ConsumeExchange(ctx, codeHash)
		if !errors.Is(err, sneatauth.ErrReservedExternalUID) {
			t.Fatalf("expected ErrReservedExternalUID on attempt 2, got: %v", err)
		}

		if retryingDB.attempts != 2 {
			t.Fatalf("expected 2 transaction attempts, got %d", retryingDB.attempts)
		}
		if retryingDB.attempt1Reads == 0 || retryingDB.attempt2Reads == 0 {
			t.Fatalf("expected reads on both attempts: attempt1=%d, attempt2=%d", retryingDB.attempt1Reads, retryingDB.attempt2Reads)
		}
		if retryingDB.attempt2Writes != 0 {
			t.Fatalf("expected 0 writes on attempt 2, got %d", retryingDB.attempt2Writes)
		}

		// Verify record was NOT deleted in underlying DB
		rec, checkErr := get[dbo4sso.Exchange](ctx, retryStore.db, exchangeKey(codeHash))
		if checkErr != nil {
			t.Fatalf("expected exchange to still exist in DB after guard rejection, got: %v", checkErr)
		}
		if rec.UserID != "reserved-stored-uid" {
			t.Fatalf("expected exchange to match, got %v", rec)
		}
	})
}

type fakeOIDCFactory struct{}

func (fakeOIDCFactory) New(context.Context, oidc4sso.ProviderConfig) (oidc4sso.Client, error) {
	return nil, nil
}

type fakeSAMLFactory struct{}

func (fakeSAMLFactory) ValidateMetadata(string) (string, error) { return "", nil }
func (fakeSAMLFactory) New(saml4sso.ProviderConfig) (saml4sso.Client, error) {
	return nil, nil
}
func (fakeSAMLFactory) Metadata() ([]byte, error) { return []byte("<metadata/>"), nil }

type fakeTrustVerifier struct{}

func (fakeTrustVerifier) ValidateConfiguration(dbo4sso.Config, string) error {
	return nil
}

func (fakeTrustVerifier) Verify(context.Context, dbo4sso.Config, oidc4sso.Identity, string, string) (oidc4sso.TrustEvidence, error) {
	return oidc4sso.TrustEvidence{}, nil
}

type fakeSpaceAccess struct{}

func (fakeSpaceAccess) RequireAdmin(context.Context, string, string) error { return nil }

type fakeSneatUsers struct{}

func (fakeSneatUsers) Ensure(context.Context, string, facade4sso.Identity) error { return nil }

type fakeMemberships struct{}

func (fakeMemberships) EnsureMember(context.Context, string, string, facade4sso.Identity) error {
	return nil
}

type countingUsers struct {
	customTokens int
}

func (c *countingUsers) FindByEmail(context.Context, string) (string, bool, error) {
	return "u1", true, nil
}

func (c *countingUsers) Create(context.Context, string, string) (string, error) {
	return "u1", nil
}

func (c *countingUsers) CustomToken(context.Context, string, string) (string, error) {
	c.customTokens++
	return "custom-token", nil
}

func sha256Hex(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

func TestServiceExchange_WithNativeStore_AccountGuard(t *testing.T) {
	ensureDalSSOTestPolicy(t)
	ctx := context.Background()

	baseDB := protectedStoreDB(t)
	store, err := NewStore(baseDB)
	if err != nil {
		t.Fatalf("failed to create store: %v", err)
	}

	cipher, err := secret4sso.NewAESGCM(make([]byte, 32))
	if err != nil {
		t.Fatalf("failed to create cipher: %v", err)
	}

	userDir := &countingUsers{}
	now := time.Now().UTC()

	svc, err := facade4sso.NewService(facade4sso.Options{
		Store:                      store,
		Cipher:                     cipher,
		OIDC:                       fakeOIDCFactory{},
		SAML:                       fakeSAMLFactory{},
		Trust:                      fakeTrustVerifier{},
		Access:                     fakeSpaceAccess{},
		Users:                      userDir,
		SneatUsers:                 fakeSneatUsers{},
		Memberships:                fakeMemberships{},
		CallbackURL:                "https://app.test/v0/sso/callback",
		ApplicationBaseURL:         "https://app.test",
		AllowedApplicationBaseURLs: []string{"https://app.test"},
		AllowedLoginHostSuffixes:   []string{"app.test"},
		Now:                        func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewService failed: %v", err)
	}

	code := "native-store-exchange-code"
	binding := "browser-binding-native"
	codeHash := sha256Hex(code)
	bindingHash := sha256Hex(binding)

	// Seed valid stored exchange with reserved UserID into the native dal4sso.Store
	exchange := dbo4sso.Exchange{
		CodeHash:           codeHash,
		UserID:             "reserved-store-uid",
		SpaceID:            "space_acme",
		Issuer:             "https://idp.test",
		Protocol:           const4sso.ProtocolOIDC,
		ConfigVersion:      1,
		BrowserBindingHash: bindingHash,
		CreatedAt:          now,
		ExpiresAt:          now.Add(time.Minute),
	}
	if err := store.PutExchange(ctx, exchange); err != nil {
		t.Fatalf("PutExchange failed: %v", err)
	}

	// Call public Service.Exchange boundary
	resp, err := svc.Exchange(ctx, code, binding)

	// Assertions per M1(a):
	// 1. assert ErrInvalidFlow AND the reserved cause
	if !errors.Is(err, facade4sso.ErrInvalidFlow) {
		t.Fatalf("expected ErrInvalidFlow, got: %v", err)
	}
	if !errors.Is(err, sneatauth.ErrReservedExternalUID) {
		t.Fatalf("expected ErrReservedExternalUID, got: %v", err)
	}

	// 2. assert no CustomToken
	if userDir.customTokens != 0 {
		t.Fatalf("expected 0 CustomToken calls, got %d", userDir.customTokens)
	}
	if resp.FirebaseCustomToken != "" {
		t.Fatalf("expected empty FirebaseCustomToken, got %q", resp.FirebaseCustomToken)
	}

	// 3. assert that the exchange remains (native store refused before deletion)
	rec, checkErr := get[dbo4sso.Exchange](ctx, baseDB, exchangeKey(codeHash))
	if checkErr != nil {
		t.Fatalf("expected exchange to remain in native store, got: %v", checkErr)
	}
	if rec.UserID != "reserved-store-uid" {
		t.Fatalf("expected exchange user %q, got %q", "reserved-store-uid", rec.UserID)
	}
}

type interposingLinkStore struct {
	*Store
	beforeLink   func(ctx context.Context, identity dbo4sso.ExternalIdentity) error
	putExchanges int
}

func (s *interposingLinkStore) LinkExternalIdentity(ctx context.Context, identity dbo4sso.ExternalIdentity) error {
	if s.beforeLink != nil {
		if err := s.beforeLink(ctx, identity); err != nil {
			return err
		}
	}
	return s.Store.LinkExternalIdentity(ctx, identity)
}

func (s *interposingLinkStore) PutExchange(ctx context.Context, exchange dbo4sso.Exchange) error {
	s.putExchanges++
	return s.Store.PutExchange(ctx, exchange)
}

type countingSneatUsers struct {
	calls int
}

func (c *countingSneatUsers) Ensure(context.Context, string, facade4sso.Identity) error {
	c.calls++
	return nil
}

type countingMemberships struct {
	calls int
}

func (c *countingMemberships) EnsureMember(context.Context, string, string, facade4sso.Identity) error {
	c.calls++
	return nil
}

type callbackOIDCClient struct {
	identity oidc4sso.Identity
	err      error
}

func (c *callbackOIDCClient) AuthorizationURL(state, nonce, pkce string) string {
	return "https://idp.test/authorize?state=" + state
}

func (c *callbackOIDCClient) ExchangeAndVerify(context.Context, string, string, string) (oidc4sso.Identity, error) {
	return c.identity, c.err
}

type callbackOIDCOptionsFactory struct {
	client oidc4sso.Client
}

func (f callbackOIDCOptionsFactory) New(context.Context, oidc4sso.ProviderConfig) (oidc4sso.Client, error) {
	return f.client, nil
}

func TestCompleteCallback_InterveningCommittedIdentity_AccountGuard(t *testing.T) {
	ensureDalSSOTestPolicy(t)
	ctx := context.Background()

	t.Run("absent_initial_lookup_with_intervening_committed_reserved_record", func(t *testing.T) {
		baseDB := protectedStoreDB(t)
		store, err := NewStore(baseDB)
		if err != nil {
			t.Fatalf("failed to create store: %v", err)
		}
		interposingStore := &interposingLinkStore{Store: store}
		cipher, err := secret4sso.NewAESGCM(make([]byte, 32))
		if err != nil {
			t.Fatalf("failed to create cipher: %v", err)
		}
		encSecret, err := cipher.Encrypt("space_acme", "client-secret-value")
		if err != nil {
			t.Fatalf("failed to encrypt secret: %v", err)
		}

		userDir := &countingUsers{}
		sneatUsers := &countingSneatUsers{}
		memberships := &countingMemberships{}
		now := time.Now().UTC()

		// Setup active config and domain route
		cfg := dbo4sso.Config{
			SpaceID:               "space_acme",
			Status:                const4sso.StatusDraft,
			Protocol:              const4sso.ProtocolOIDC,
			EmailDomains:          []string{"acme.test"},
			Issuer:                "https://idp.test",
			ClientID:              "client-id",
			EncryptedClientSecret: encSecret,
			Version:               1,
			UpdatedAt:             now,
			UpdatedByUserID:       "u-admin",
		}
		if err := store.SaveConfig(ctx, cfg); err != nil {
			t.Fatalf("SaveConfig failed: %v", err)
		}
		cfg.Status = const4sso.StatusActive
		cfg.VerifiedAt = &now
		cfg.VerifiedByUserID = "u-admin"
		cfg.TrustEvidence = "verified-trust"
		route := dbo4sso.DomainRoute{
			Domain:        "acme.test",
			SpaceID:       "space_acme",
			Status:        const4sso.StatusActive,
			Issuer:        "https://idp.test",
			Protocol:      const4sso.ProtocolOIDC,
			ConfigVersion: 1,
			ActivatedAt:   now,
		}
		if err := store.Activate(ctx, cfg, route, nil); err != nil {
			t.Fatalf("Activate failed: %v", err)
		}

		const subject = "subject-absent-to-committed"
		oidcClient := &callbackOIDCClient{
			identity: oidc4sso.Identity{
				Issuer:               "https://idp.test",
				Subject:              subject,
				Email:                "alice@acme.test",
				EmailVerified:        true,
				EmailVerifiedPresent: true,
				Name:                 "Alice Absent",
			},
		}

		svc, err := facade4sso.NewService(facade4sso.Options{
			Store:                      interposingStore,
			Cipher:                     cipher,
			OIDC:                       callbackOIDCOptionsFactory{client: oidcClient},
			SAML:                       fakeSAMLFactory{},
			Trust:                      fakeTrustVerifier{},
			Access:                     fakeSpaceAccess{},
			Users:                      userDir,
			SneatUsers:                 sneatUsers,
			Memberships:                memberships,
			CallbackURL:                "https://app.test/v0/sso/callback",
			ApplicationBaseURL:         "https://app.test",
			AllowedApplicationBaseURLs: []string{"https://app.test"},
			AllowedLoginHostSuffixes:   []string{"app.test", "acme.test"},
			Now:                        func() time.Time { return now },
			Random:                     func() (string, error) { return "random-test-state", nil },
		})
		if err != nil {
			t.Fatalf("NewService failed: %v", err)
		}

		state := "state-absent-test"
		code := "code-absent-test"
		flow := dbo4sso.Flow{
			StateHash:          sha256Hex(state),
			Kind:               const4sso.FlowKindLogin,
			Protocol:           const4sso.ProtocolOIDC,
			SpaceID:            "space_acme",
			ExpectedDomain:     "acme.test",
			BrowserBindingHash: sha256Hex("browser-binding"),
			Nonce:              "nonce-absent",
			PKCEVerifier:       "pkce-absent",
			ConfigVersion:      1,
			ApplicationBaseURL: "https://app.test",
			CreatedAt:          now,
			ExpiresAt:          now.Add(time.Hour),
		}
		if err := store.PutFlow(ctx, flow); err != nil {
			t.Fatalf("PutFlow failed: %v", err)
		}

		expectedKey := sha256Hex(const4sso.ProtocolOIDC + "\x00https://idp.test\x00" + subject)

		// Interpose a real committed transaction before LinkExternalIdentity:
		// commits a record with reserved UserID into the underlying native DB
		interposingStore.beforeLink = func(ctx context.Context, identity dbo4sso.ExternalIdentity) error {
			return baseDB.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				rec := dbo4sso.ExternalIdentity{
					Key:             expectedKey,
					Provider:        const4sso.ProtocolOIDC,
					Issuer:          "https://idp.test",
					Subject:         subject,
					UserID:          "reserved-store-uid",
					SpaceIDs:        []string{"space_acme"},
					EmailAtLinkTime: "alice@acme.test",
					LinkedAt:        now,
				}
				return tx.Set(ctx, newRecord(identityKey(expectedKey), &rec))
			})
		}

		// Call CompleteCallback: lookup saw absent, but native LinkExternalIdentity encounters
		// the intervening committed record with reserved UserID, executing service.go:710
		_, err = svc.CompleteCallback(ctx, state, code)
		if !errors.Is(err, facade4sso.ErrInvalidFlow) {
			t.Fatalf("expected ErrInvalidFlow, got: %v", err)
		}
		if !errors.Is(err, sneatauth.ErrReservedExternalUID) {
			t.Fatalf("expected ErrReservedExternalUID cause, got: %v", err)
		}

		// Sol review requirements: zero later Ensure, EnsureMember, PutExchange
		if sneatUsers.calls != 0 {
			t.Fatalf("expected 0 SneatUsers.Ensure calls, got %d", sneatUsers.calls)
		}
		if memberships.calls != 0 {
			t.Fatalf("expected 0 Memberships.EnsureMember calls, got %d", memberships.calls)
		}
		if interposingStore.putExchanges != 0 {
			t.Fatalf("expected 0 PutExchange calls, got %d", interposingStore.putExchanges)
		}

		// Native DB record preserved with reserved UserID (no relink mutation)
		persisted, err := store.GetExternalIdentity(ctx, expectedKey)
		if err != nil {
			t.Fatalf("failed to reload persisted identity: %v", err)
		}
		if persisted.UserID != "reserved-store-uid" {
			t.Fatalf("expected persisted UserID %q, got %q", "reserved-store-uid", persisted.UserID)
		}
	})

	t.Run("existing_ordinary_lookup_with_intervening_committed_reserved_record", func(t *testing.T) {
		baseDB := protectedStoreDB(t)
		store, err := NewStore(baseDB)
		if err != nil {
			t.Fatalf("failed to create store: %v", err)
		}
		interposingStore := &interposingLinkStore{Store: store}
		cipher, err := secret4sso.NewAESGCM(make([]byte, 32))
		if err != nil {
			t.Fatalf("failed to create cipher: %v", err)
		}
		encSecret, err := cipher.Encrypt("space_acme", "client-secret-value")
		if err != nil {
			t.Fatalf("failed to encrypt secret: %v", err)
		}

		userDir := &countingUsers{}
		sneatUsers := &countingSneatUsers{}
		memberships := &countingMemberships{}
		now := time.Now().UTC()

		// Setup active config and domain route
		cfg := dbo4sso.Config{
			SpaceID:               "space_acme",
			Status:                const4sso.StatusDraft,
			Protocol:              const4sso.ProtocolOIDC,
			EmailDomains:          []string{"acme.test"},
			Issuer:                "https://idp.test",
			ClientID:              "client-id",
			EncryptedClientSecret: encSecret,
			Version:               1,
			UpdatedAt:             now,
			UpdatedByUserID:       "u-admin",
		}
		if err := store.SaveConfig(ctx, cfg); err != nil {
			t.Fatalf("SaveConfig failed: %v", err)
		}
		cfg.Status = const4sso.StatusActive
		cfg.VerifiedAt = &now
		cfg.VerifiedByUserID = "u-admin"
		cfg.TrustEvidence = "verified-trust"
		route := dbo4sso.DomainRoute{
			Domain:        "acme.test",
			SpaceID:       "space_acme",
			Status:        const4sso.StatusActive,
			Issuer:        "https://idp.test",
			Protocol:      const4sso.ProtocolOIDC,
			ConfigVersion: 1,
			ActivatedAt:   now,
		}
		if err := store.Activate(ctx, cfg, route, nil); err != nil {
			t.Fatalf("Activate failed: %v", err)
		}

		const subject = "subject-existing-to-committed"
		expectedKey := sha256Hex(const4sso.ProtocolOIDC + "\x00https://idp.test\x00" + subject)

		// Seed initial ordinary identity in native store
		initialIdentity := dbo4sso.ExternalIdentity{
			Key:             expectedKey,
			Provider:        const4sso.ProtocolOIDC,
			Issuer:          "https://idp.test",
			Subject:         subject,
			UserID:          "ordinary-allowed-user",
			SpaceIDs:        []string{"space_acme"},
			EmailAtLinkTime: "alice2@acme.test",
			LinkedAt:        now,
		}
		if err := store.LinkExternalIdentity(ctx, initialIdentity); err != nil {
			t.Fatalf("initial LinkExternalIdentity failed: %v", err)
		}

		oidcClient := &callbackOIDCClient{
			identity: oidc4sso.Identity{
				Issuer:               "https://idp.test",
				Subject:              subject,
				Email:                "alice2@acme.test",
				EmailVerified:        true,
				EmailVerifiedPresent: true,
				Name:                 "Alice Existing",
			},
		}

		svc, err := facade4sso.NewService(facade4sso.Options{
			Store:                      interposingStore,
			Cipher:                     cipher,
			OIDC:                       callbackOIDCOptionsFactory{client: oidcClient},
			SAML:                       fakeSAMLFactory{},
			Trust:                      fakeTrustVerifier{},
			Access:                     fakeSpaceAccess{},
			Users:                      userDir,
			SneatUsers:                 sneatUsers,
			Memberships:                memberships,
			CallbackURL:                "https://app.test/v0/sso/callback",
			ApplicationBaseURL:         "https://app.test",
			AllowedApplicationBaseURLs: []string{"https://app.test"},
			AllowedLoginHostSuffixes:   []string{"app.test", "acme.test"},
			Now:                        func() time.Time { return now },
			Random:                     func() (string, error) { return "random-test-state", nil },
		})
		if err != nil {
			t.Fatalf("NewService failed: %v", err)
		}

		state := "state-existing-test"
		code := "code-existing-test"
		flow := dbo4sso.Flow{
			StateHash:          sha256Hex(state),
			Kind:               const4sso.FlowKindLogin,
			Protocol:           const4sso.ProtocolOIDC,
			SpaceID:            "space_acme",
			ExpectedDomain:     "acme.test",
			BrowserBindingHash: sha256Hex("browser-binding"),
			Nonce:              "nonce-existing",
			PKCEVerifier:       "pkce-existing",
			ConfigVersion:      1,
			ApplicationBaseURL: "https://app.test",
			CreatedAt:          now,
			ExpiresAt:          now.Add(time.Hour),
		}
		if err := store.PutFlow(ctx, flow); err != nil {
			t.Fatalf("PutFlow failed: %v", err)
		}

		// Interpose a real committed transaction before LinkExternalIdentity:
		// mutates the stored record to reserved UserID in the underlying native DB
		interposingStore.beforeLink = func(ctx context.Context, identity dbo4sso.ExternalIdentity) error {
			return baseDB.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				rec := dbo4sso.ExternalIdentity{
					Key:             expectedKey,
					Provider:        const4sso.ProtocolOIDC,
					Issuer:          "https://idp.test",
					Subject:         subject,
					UserID:          "reserved-store-uid",
					SpaceIDs:        []string{"space_acme"},
					EmailAtLinkTime: "alice2@acme.test",
					LinkedAt:        now,
				}
				return tx.Set(ctx, newRecord(identityKey(expectedKey), &rec))
			})
		}

		// Call CompleteCallback: lookup saw ordinary existing identity, but native
		// LinkExternalIdentity re-reads current.UserID and returns ErrReservedExternalUID,
		// executing service.go:726
		_, err = svc.CompleteCallback(ctx, state, code)
		if !errors.Is(err, facade4sso.ErrInvalidFlow) {
			t.Fatalf("expected ErrInvalidFlow, got: %v", err)
		}
		if !errors.Is(err, sneatauth.ErrReservedExternalUID) {
			t.Fatalf("expected ErrReservedExternalUID cause, got: %v", err)
		}

		// Sol review requirements: zero later Ensure, EnsureMember, PutExchange
		if sneatUsers.calls != 0 {
			t.Fatalf("expected 0 SneatUsers.Ensure calls, got %d", sneatUsers.calls)
		}
		if memberships.calls != 0 {
			t.Fatalf("expected 0 Memberships.EnsureMember calls, got %d", memberships.calls)
		}
		if interposingStore.putExchanges != 0 {
			t.Fatalf("expected 0 PutExchange calls, got %d", interposingStore.putExchanges)
		}

		// Native DB record preserved with reserved UserID (no relink mutation)
		persisted, err := store.GetExternalIdentity(ctx, expectedKey)
		if err != nil {
			t.Fatalf("failed to reload persisted identity: %v", err)
		}
		if persisted.UserID != "reserved-store-uid" {
			t.Fatalf("expected persisted UserID %q, got %q", "reserved-store-uid", persisted.UserID)
		}
	})
}
