package const4userus

// RegistrationApp is a stable app identity used only to classify a user's
// first-registration event. It carries no permission or capability.
type RegistrationApp struct {
	ID    string
	Label string
}

var registrationApps = map[string]RegistrationApp{
	"sneat":   {ID: "sneat", Label: "Sneat.app"},
	"datatug": {ID: "datatug", Label: "DataTug.app"},
}

func LookupRegistrationApp(id string) (RegistrationApp, bool) {
	app, ok := registrationApps[id]
	return app, ok
}

func RegistrationApps() []RegistrationApp {
	return []RegistrationApp{registrationApps["datatug"], registrationApps["sneat"]}
}
