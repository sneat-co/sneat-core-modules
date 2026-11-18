//go:build integration

package facade4wallet

import (
	"net"
	"os"
	"strings"
	"testing"

	"cloud.google.com/go/firestore"
	"github.com/dal-go/dalgo2firestore"
	"github.com/stretchr/testify/require"
	"google.golang.org/api/option"
)

func TestCombinedReturnPhysicalFirestore(t *testing.T) {
	host, _, err := net.SplitHostPort(os.Getenv("FIRESTORE_EMULATOR_HOST"))
	require.NoError(t, err)
	require.Equal(t, "127.0.0.1", host)
	project := os.Getenv("GCLOUD_PROJECT")
	require.True(t, strings.HasPrefix(project, "demo-"))
	client, err := firestore.NewClient(t.Context(), project, option.WithoutAuthentication())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, client.Close()) })
	exerciseCombinedReturn(t, dalgo2firestore.NewDatabase("(default)", client), true)
}
