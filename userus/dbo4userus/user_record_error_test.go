package dbo4userus

import (
	"errors"
	"strings"
	"testing"

	"github.com/strongo/validation"
)

func TestInvalidRecordErrorKeepsOnlySafeFieldNames(t *testing.T) {
	for _, tc := range []struct {
		name, cause, want string
		secrets           []string
	}{
		{name: "map_key", cause: "bad value for field [emails[a@example.test]]: missing", want: "fields=[emails]", secrets: []string{"a@example.test"}},
		{name: "nested", cause: "bad value for field [ContactBase]: bad value for field [countryID]: too long", want: "fields=[ContactBase, countryID]"},
		{name: "quote_and_newline", cause: "bad value for field [a\"q\nb@c.d]: x", want: "fields=[a]", secrets: []string{"q\nb@c.d", "\""}},
		{name: "spaces", cause: "bad value for field [phone +10000000009]: x", want: "fields=[phone]", secrets: []string{"+10000000009"}},
		{name: "literal_in_message", cause: "bad value for field [title]: got \"bad value for field [Secret Name\" ok]\"", want: "fields=[title, Secret]", secrets: []string{"Name"}},
		{name: "name_at_end", cause: "bad value for field [tail", want: "fields=[tail]"},
		{name: "empty_name", cause: "bad value for field []: x", want: "fields=[unknown]"},
		{name: "no_field", cause: "mail: expected single address, got \",b@example.test\"", want: "fields=[unknown]", secrets: []string{"b@example.test"}},
		{name: "duplicate", cause: "bad value for field [emails[a]]\nbad value for field [emails[b]]", want: "fields=[emails]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cause := errors.New(tc.cause)
			err := InvalidRecordError("user record is not valid", "u1", cause)
			text := err.Error()
			if text != "user record is not valid: userID=u1 "+tc.want {
				t.Errorf("error = %q, want the fields %s", text, tc.want)
			}
			for _, secret := range tc.secrets {
				if strings.Contains(text, secret) {
					t.Errorf("error carries %q: %q", secret, text)
				}
			}
			if !errors.Is(err, cause) {
				t.Error("error must unwrap to its cause")
			}
		})
	}
	fieldErr := validation.NewErrBadRecordFieldValue("phones[+10000000009]", "missing")
	if err := InvalidRecordError("x", "u1", fieldErr); !validation.IsBadFieldValueError(err) {
		t.Errorf("a field validation cause must still classify: %v", err)
	}
}
