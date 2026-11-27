//go:build integration

package facade4auth

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"cloud.google.com/go/firestore"
	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/dalgo2firestore"
	"github.com/google/uuid"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/stretchr/testify/require"
	"google.golang.org/api/option"
)

// carbonEmulator returns a setup on the test-owned Firestore emulator, wrapped in strictUpdateDB, and a
// run prefix so each run uses fresh user IDs.
func carbonEmulator(t *testing.T) (ensureDefaultSpacesSetup, string) {
	host, project := os.Getenv("FIRESTORE_EMULATOR_HOST"), os.Getenv("GCLOUD_PROJECT")
	if host == "" || project == "" {
		t.Skip("test-owned Firestore emulator and GCLOUD_PROJECT required")
	}
	if (!strings.HasPrefix(host, "127.0.0.1:") && !strings.HasPrefix(host, "localhost:")) || !strings.HasPrefix(project, "demo-") {
		t.Fatal("refusing non-local or non-demo Firestore emulator")
	}
	baseCtx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	t.Cleanup(cancel)
	client, err := firestore.NewClient(baseCtx, project, option.WithoutAuthentication())
	require.NoError(t, err)
	t.Cleanup(func() { _ = client.Close() })
	db := strictUpdateDB{DB: dalgo2firestore.NewDatabase("(default)", client), writes: new(writeLog)}
	run := strings.ReplaceAll(uuid.NewString(), "-", "")[:10] + "-"
	return func(t *testing.T, userID string) (facade.ContextWithUser, dal.DB) {
		return facade.NewContextWithUserID(facade.WithSneatDB(baseCtx, db), userID), db
	}, run
}

func TestCarbonFirestoreB2(t *testing.T) {
	s, run := carbonEmulator(t)
	runCarbonB2(t, "b2-"+run, s)
}

func TestCarbonFirestoreM3Resolver(t *testing.T) {
	s, run := carbonEmulator(t)
	runCarbonM3Resolver(t, "m3r-"+run, s)
}

func TestCarbonFirestoreM3(t *testing.T) {
	s, run := carbonEmulator(t)
	runCarbonM3(t, "m3-"+run, s)
}

func TestCarbonFirestoreM5NoSpacesUpdateValid(t *testing.T) {
	s, run := carbonEmulator(t)
	runCarbonM5NoSpacesUpdateValid(t, "m5-"+run, s)
}

func TestCarbonFirestoreM6Unmodeled(t *testing.T) {
	s, run := carbonEmulator(t)
	runCarbonM6UnmodeledWithInitData(t, "m6-"+run, s)
}

func TestCarbonFirestoreM6Concurrent(t *testing.T) {
	s, run := carbonEmulator(t)
	runCarbonM6Concurrent(t, "m6-"+run, s)
}

func TestCarbonFirestoreMinor7(t *testing.T) {
	s, run := carbonEmulator(t)
	runCarbonMinor7(t, "m7-"+run, s)
}

func TestCarbonFirestoreGender(t *testing.T) {
	s, run := carbonEmulator(t)
	runCarbonGender(t, "gender-"+run, s)
}

func TestCarbonFirestoreAgeGroup(t *testing.T) {
	s, run := carbonEmulator(t)
	runCarbonAgeGroup(t, "agegroup-"+run, s)
}
