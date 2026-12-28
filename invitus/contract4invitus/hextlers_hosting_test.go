package contract4invitus

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestHextlersHostingInviteCode(t *testing.T) {
	entropy := [24]byte{0x56, 0x02, 0xff, 0xb9}
	code := HextlersHostingInviteCode(entropy)
	encoded, ok := strings.CutPrefix(code, HextlersHostingInviteCodePrefix)
	require.True(t, ok)
	require.Len(t, encoded, 32)
	decoded, err := base64.RawURLEncoding.Strict().DecodeString(encoded)
	require.NoError(t, err)
	require.Equal(t, entropy[:], decoded)
}

func TestNormalizeHextlersHostingInviteAddress(t *testing.T) {
	cases := map[string]string{
		"  Sam+tag@EXAMPLE.ORG \t":               "Sam+tag@example.org",
		"Sam+tag@bücher.example":                 "Sam+tag@xn--bcher-kva.example",
		"Sam+tag@xn--bcher-kva.example":          "Sam+tag@xn--bcher-kva.example",
		"sam+tag@bücher.example":                 "sam+tag@xn--bcher-kva.example",
		"Sam+tag@faß.example":                    "Sam+tag@xn--fa-hia.example",
		"Sam+tag@fass.example":                   "Sam+tag@fass.example",
		"Sam+tag@İ.example":                      "Sam+tag@xn--i-9bb.example",
		"Sam+tag@I.example":                      "Sam+tag@i.example",
		strings.Repeat("a", 65) + "@example.org": strings.Repeat("a", 65) + "@example.org",
	}
	for input, expected := range cases {
		t.Run(input, func(t *testing.T) {
			address, err := NormalizeHextlersHostingInviteAddress(input)
			require.NoError(t, err)
			require.Equal(t, expected, address)
		})
	}
	for _, input := range []string{
		"", "Sam", "@example.org", "sam@", "a@b@example.org",
		"Name <sam@example.org>", "sam(comment)@example.org", "sam@a.example,b@example.test",
		"sam@example.org\r\nBcc: q@example.org", "sam..test@example.org", "sam@[127.0.0.1]",
		"sam@example.org.", "sam@example..org", "sam@-example.org", "sam@example-.org",
		"sam@_example.org", "sam@example\u0000.org", "sam@ex\u200dample.org", "sam@اabc.example",
		"sam@" + strings.Repeat("a", 64) + ".org", "sam@" + strings.Repeat(strings.Repeat("a", 63)+".", 4) + "org",
	} {
		t.Run(input, func(t *testing.T) {
			address, err := NormalizeHextlersHostingInviteAddress(input)
			require.ErrorIs(t, err, ErrHextlersHostingInviteAddress)
			require.Empty(t, address)
		})
	}
}
