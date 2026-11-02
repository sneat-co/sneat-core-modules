// Copyright 2026 Sneat.app

package authority

import (
	"bytes"
	"context"
	"io"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/facade4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/stretchr/testify/require"
)

func TestAuthorityReadFreshMetadataReleaseRefusesRemovedMembership(t *testing.T) {
	s, db, _, actor, product, bearer, _ := ownedBundleCredential(t)
	contributor(t)
	created, err := s.CreateSpace(context.Background(), actor, dto4spaceus.CreateSpaceRequest{Type: coretypes.SpaceTypeCompany, Title: "Owned release fixture", RequestID: "owned-metadata-release"})
	require.NoError(t, err)
	created.Space.Data.Modules = []string{"datatug"}
	put(t, db, created.Space.Key, created.Space.Data)
	member := new(facade4spaceus.CurrentSpaceAccessAuthority)
	var frozen []byte
	require.NoError(t, product.Read(context.Background(), bearer, func(ctx context.Context, reader dal.ReadSession, read ReadAuthority) error {
		if err := read.VerifySpaceRealm(created.Space.ID); err != nil {
			return err
		}
		if err := member.VerifyCurrentMemberInSession(ctx, reader, created.Space.ID, "datatug", read.AuthorityID()); err != nil {
			return err
		}
		frozen = []byte("owned protected metadata")
		return nil
	}))
	require.NotEmpty(t, frozen)
	// The old reverse user brief deliberately survives. Current Space membership
	// must still be checked by the new release read's owning session.
	created.Space.Data.UserIDs = []string{"ownedothermember"}
	put(t, db, created.Space.Key, created.Space.Data)
	var output bytes.Buffer
	verify := func(ctx context.Context, reader dal.ReadSession, read ReadAuthority) error {
		if err := read.VerifySpaceRealm(created.Space.ID); err != nil {
			return err
		}
		return member.VerifyCurrentMemberInSession(ctx, reader, created.Space.ID, "datatug", read.AuthorityID())
	}
	err = publishStagedProtectedMetadata(context.Background(), product, bearer, &output, verify, func(context.Context, dal.ReadSession, ReadAuthority) ([]byte, error) {
		return bytes.Clone(frozen), nil
	})
	require.Equal(t, ErrDenied, err)
	require.Zero(t, output.Len())
}

// This is a bounded release example, not a transport or streaming API. A real
// consumer must retain its original lifetime and stage every protected chunk.
func publishStagedProtectedMetadata(ctx context.Context, product *ProductOAuth, bearer string, output io.Writer, verify func(context.Context, dal.ReadSession, ReadAuthority) error, stage func(context.Context, dal.ReadSession, ReadAuthority) ([]byte, error)) error {
	var staged []byte
	var until time.Time
	defer func() { clear(staged) }()
	err := product.Read(ctx, bearer, func(ctx context.Context, reader dal.ReadSession, read ReadAuthority) error {
		// A transaction retry replaces privately staged bytes rather than
		// appending or retaining the previous attempt's buffer.
		clear(staged)
		staged = nil
		until = read.ValidUntil()
		if err := verify(ctx, reader, read); err != nil {
			return err
		}
		var err error
		staged, err = stage(ctx, reader, read)
		return err
	})
	if err != nil {
		return err
	}
	if ctx.Err() != nil || until.IsZero() || !product.owner.config.Now().Before(until) {
		return ErrDenied
	}
	// Revalidate current domain membership after possibly long staging. The
	// first read's lifetime remains the ceiling even if a later source changes.
	releaseCtx, cancel := context.WithDeadline(ctx, until)
	defer cancel()
	releaseCtx, cancelFresh := context.WithTimeout(releaseCtx, 5*time.Second)
	defer cancelFresh()
	if err := product.Read(releaseCtx, bearer, verify); err != nil {
		return err
	}
	if releaseCtx.Err() != nil || ctx.Err() != nil || !product.owner.config.Now().Before(until) {
		return ErrDenied
	}
	_, err = output.Write(staged)
	return err
}

func TestAuthorityReadStagesUntilPostSnapshotChecksComplete(t *testing.T) {
	for _, scenario := range []string{"valid", "membership-removed", "binding-revoked", "lookup-unavailable", "request-canceled", "original-expired"} {
		t.Run(scenario, func(t *testing.T) {
			s, raw, native := fixture(t)
			now := native.AuthTime
			s.config.Now = func() time.Time { return now }
			actor, err := s.Enroll(t.Context(), "owned.fixture.token")
			require.NoError(t, err)
			contributor(t)
			created, err := s.CreateSpace(t.Context(), actor, dto4spaceus.CreateSpaceRequest{Type: coretypes.SpaceTypeCompany, Title: "Owned staged release", RequestID: "owned-staged-release"})
			require.NoError(t, err)
			created.Space.Data.Modules = []string{"datatug"}
			put(t, raw, created.Space.Key, created.Space.Data)
			probe := &authorityReadProbe{DB: raw}
			s.config.DB = probe
			product, err := s.NewProductOAuth(ownedOAuthConfig())
			require.NoError(t, err)
			token := ownedDeviceToken(t, product)
			probe.calls = 0
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if scenario == "lookup-unavailable" {
				probe.failAt = 3
			}
			var originalUntil time.Time
			probe.after = func(call int) {
				if call != 2 {
					return
				}
				switch scenario {
				case "membership-removed":
					created.Space.Data.UserIDs = []string{"ownedothermember"}
					put(t, raw, created.Space.Key, created.Space.Data)
				case "binding-revoked":
					binding := loadBinding(t, s, raw, native.Subject)
					binding.Status = "revoked"
					put(t, raw, authKey("authorityBindings", s.bindingID(native.Subject)), &binding)
				case "request-canceled":
					cancel()
				case "original-expired":
					now = originalUntil
				}
			}
			output := httptest.NewRecorder()
			var privateStage []byte
			member := new(facade4spaceus.CurrentSpaceAccessAuthority)
			verify := func(ctx context.Context, reader dal.ReadSession, read ReadAuthority) error {
				if err := read.VerifySpaceRealm(created.Space.ID); err != nil {
					return err
				}
				return member.VerifyCurrentMemberInSession(ctx, reader, created.Space.ID, "datatug", read.AuthorityID())
			}
			err = publishStagedProtectedMetadata(ctx, product, token.AccessToken, output, verify, func(_ context.Context, _ dal.ReadSession, read ReadAuthority) ([]byte, error) {
				originalUntil = read.ValidUntil()
				privateStage = []byte("owned protected metadata")
				return privateStage, nil
			})
			require.NotEmpty(t, privateStage, "every scenario must execute the staging callback")
			require.Equal(t, make([]byte, len(privateStage)), privateStage, "staging retained protected bytes")
			if scenario == "valid" {
				require.NoError(t, err)
				require.Equal(t, "owned protected metadata", output.Body.String())
			} else {
				require.Error(t, err)
				require.Zero(t, output.Body.Len(), "protected bytes reached the external writer before final checks")
			}
		})
	}
}
