package dbo4wallet

import (
	"strings"
	"testing"
)

func TestValidateDocumentID(t *testing.T) {
	cases := []struct {
		name    string
		id      string
		wantErr bool
	}{
		{"simple", "earning-1", false},
		{"colon-key", "askstage:show:s1:fee:pro", false},
		{"max-bytes", strings.Repeat("a", MaxDocumentIDLength), false},
		{"dots-in-name", "a.b..c", false},
		{"triple-dot", "...", false},
		{"two-underscores", "__", false},
		{"three-underscores", "___", false},
		{"leading-underscores-only", "__prefix", false},
		{"trailing-underscores-only", "suffix__", false},
		{"inner-double-underscores", "a__b__c", false},
		{"empty", "", true},
		{"spaces-only", "   ", true},
		{"leading-space", " a", true},
		{"trailing-space", "a ", true},
		{"too-long-ascii", strings.Repeat("a", MaxDocumentIDLength+1), true},
		{"too-long-multibyte", strings.Repeat("é", MaxDocumentIDLength/2+1), true},
		{"slash-only", "/", true},
		{"slash-inside", "a/b", true},
		{"slash-leading", "/a", true},
		{"slash-trailing", "a/", true},
		{"single-dot", ".", true},
		{"double-dot", "..", true},
		{"reserved-empty-inner", "____", true},
		{"reserved-name", "__name__", true},
		{"reserved-newline", "__\n__", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateDocumentID("idempotencyKey", tc.id)
			if (err != nil) != tc.wantErr {
				t.Fatalf("ValidateDocumentID(%q) err=%v, wantErr=%v", tc.id, err, tc.wantErr)
			}
			if err != nil && !strings.Contains(err.Error(), "idempotencyKey") {
				t.Fatalf("error %q must name the field", err.Error())
			}
		})
	}
}
