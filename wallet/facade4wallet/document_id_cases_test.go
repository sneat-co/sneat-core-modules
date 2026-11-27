package facade4wallet

import (
	"strings"

	"github.com/sneat-co/sneat-core-modules/wallet/dbo4wallet"
)

// invalidDocumentIDs are IDs that dbo4wallet.ValidateDocumentID refuses; the
// earnings and promo request validators are tested against each of them.
var invalidDocumentIDs = []struct {
	name string
	id   string
}{
	{"empty", ""},
	{"too-long", strings.Repeat("a", dbo4wallet.MaxDocumentIDLength+1)},
	{"slash", "a/b"},
	{"single-dot", "."},
	{"double-dot", ".."},
	{"reserved-dunder", "__name__"},
	{"leading-space", " k"},
	{"trailing-space", "k "},
}
