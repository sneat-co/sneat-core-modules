package contract4invitus

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestHextlersClaimStateKeepsServerEvidencePrivate(t *testing.T) {
	state := HextlersClaimState{Recipient: "test-recipient@example.com"}
	payload, err := json.Marshal(state)
	require.NoError(t, err)
	require.JSONEq(t, `{}`, string(payload))
	require.Equal(t, "{private}", fmt.Sprintf("%+v", state))
	require.ErrorIs(t, json.Unmarshal([]byte(`{}`), &state), ErrHextlersClaimDenied)
}
