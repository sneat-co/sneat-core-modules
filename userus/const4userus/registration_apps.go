package const4userus

import "sort"

// RegistrationApp is a stable app identity. It classifies a user's
// first-registration event and selects the app's sign-up policy
// (NoDefaultSpaces). It grants no permission: the ID is a client-supplied
// claim validated only against this closed catalog, so a policy may only ever
// make sign-up do less.
type RegistrationApp struct {
	ID    string `json:"id"`
	Label string `json:"label"`

	// NoDefaultSpaces is a code-only sign-up policy: a user whose init request
	// names this app gets no default family and personal Spaces. Nothing
	// creates them automatically later: a later init from another product adds
	// them only while the user still has no Space at all. It is enforced in
	// facade4auth.CreateUserRecordsTxWorkerForApp and never serialised, so the
	// catalog's wire shape stays {id, label}.
	NoDefaultSpaces bool `json:"-"`
}

// registrationApps is the closed first-party app catalog. The first-party
// literals from @sneat/core-public and current app composition roots are both
// included; the open string arm of SneatApp is deliberately not accepted here.
var registrationApps = map[string]RegistrationApp{
	"aaproject":        {ID: "aaproject", Label: "aaproject"},
	"agendum":          {ID: "agendum", Label: "agendum"},
	"askstage":         {ID: "askstage", Label: "AskStage.tv", NoDefaultSpaces: true},
	"bookius":          {ID: "bookius", Label: "Bookius.app"},
	"budgetus":         {ID: "budgetus", Label: "Budgetus.app"},
	"class":            {ID: "class", Label: "class"},
	"colivius":         {ID: "colivius", Label: "Colivius"},
	"commitius":        {ID: "commitius", Label: "Commitius.app"},
	"communitycentrum": {ID: "communitycentrum", Label: "NoticeBoard.cc"},
	"contactus":        {ID: "contactus", Label: "Contactus.app"},
	"creche":           {ID: "creche", Label: "creche"},
	"datatug":          {ID: "datatug", Label: "DataTug.app"},
	"debtus":           {ID: "debtus", Label: "Debtus.app"},
	"docus":            {ID: "docus", Label: "Docus.app"},
	"dream7":           {ID: "dream7", Label: "dream7"},
	"eventus":          {ID: "eventus", Label: "eventus"},
	"feis":             {ID: "feis", Label: "feis"},
	"formius":          {ID: "formius", Label: "Formius.app"},
	"gameboard":        {ID: "gameboard", Label: "GameBoard.live"},
	"kidsclub":         {ID: "kidsclub", Label: "Kids Club"},
	"listus":           {ID: "listus", Label: "Listus.app"},
	"localius":         {ID: "localius", Label: "Localius.app"},
	"logist":           {ID: "logist", Label: "Logistus.app"},
	"motorius":         {ID: "motorius", Label: "motorius"},
	"neighbours":       {ID: "neighbours", Label: "neighbours"},
	"parish":           {ID: "parish", Label: "parish"},
	"prioritarius":     {ID: "prioritarius", Label: "Prioritarius.app"},
	"renewon":          {ID: "renewon", Label: "RenewOn.app"},
	"requoter":         {ID: "requoter", Label: "Requoter.app"},
	"renterra":         {ID: "renterra", Label: "renterra"},
	"remindius":        {ID: "remindius", Label: "Remindius.app"},
	"rsvp":             {ID: "rsvp", Label: "rsvp"},
	"rsvpexpress":      {ID: "rsvpexpress", Label: "Rsvpexpress.app"},
	"schoolus":         {ID: "schoolus", Label: "School Portal"},
	"sizeus":           {ID: "sizeus", Label: "SizeChart"},
	"sneat":            {ID: "sneat", Label: "Sneat.app"},
	"sneatclub":        {ID: "sneatclub", Label: "Sneat Club"},
	"sourcer":          {ID: "sourcer", Label: "Sourcer.app"},
	"sportclubs":       {ID: "sportclubs", Label: "sportclubs"},
	"sportius":         {ID: "sportius", Label: "Sportius.app"},
	"splitus":          {ID: "splitus", Label: "Splitus.app"},
	"team":             {ID: "team", Label: "Sneat.team"},
	"togethered":       {ID: "togethered", Label: "Togethered.app"},
	"trackus":          {ID: "trackus", Label: "AnyMeter.app"},
	"tournament":       {ID: "tournament", Label: "tournament"},
	"work":             {ID: "work", Label: "Sneat Work"},
	"yardius":          {ID: "yardius", Label: "Yardius"},
	"yachtius":         {ID: "yachtius", Label: "yachtius"},
}

func LookupRegistrationApp(id string) (RegistrationApp, bool) {
	app, ok := registrationApps[id]
	return app, ok
}

// CreatesDefaultSpacesOnSignUp reports whether user init for appID creates the
// default family and personal Spaces. It is true for an empty or unknown app
// ID and for every catalog app except those marked NoDefaultSpaces.
func CreatesDefaultSpacesOnSignUp(appID string) bool {
	return !registrationApps[appID].NoDefaultSpaces
}

func RegistrationApps() []RegistrationApp {
	ids := make([]string, 0, len(registrationApps))
	for id := range registrationApps {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	apps := make([]RegistrationApp, 0, len(ids))
	for _, id := range ids {
		apps = append(apps, registrationApps[id])
	}
	return apps
}
