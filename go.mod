module github.com/sneat-co/sneat-core-modules

// https://github.com/sneat-co/sneat-core-modules/actions

go 1.26

//replace github.com/sneat-co/sneat-go-core => ../sneat-go-core

//replace github.com/dal-go/dalgo => ../../dal-go/dalgo

require (
	github.com/bots-go-framework/bots-fw-store v0.10.5
	github.com/crediterra/money v0.3.1
	github.com/dal-go/dalgo v0.63.1
	github.com/golang-jwt/jwt/v5 v5.3.1
	github.com/gosimple/slug v1.15.0
	github.com/pquerna/ffjson v0.0.0-20190930134022-aa0246cd15f7
	github.com/sneat-co/ext-contactus/backend v0.1.2
	github.com/sneat-co/sneat-go-core v0.60.4
	github.com/sneat-co/sneat-translations v0.9.0
	github.com/stretchr/testify v1.11.1
	github.com/strongo/delaying v0.2.3
	github.com/strongo/facebook v1.8.1
	github.com/strongo/i18n v0.8.13
	github.com/strongo/logus v0.4.1
	github.com/strongo/random v0.0.1
	github.com/strongo/slice v0.3.5
	github.com/strongo/strongoapp v0.31.48
	github.com/strongo/validation v0.0.10
	go.uber.org/mock v0.6.0
	golang.org/x/crypto v0.53.0
)

require (
	github.com/RoaringBitmap/roaring/v2 v2.21.0 // indirect
	github.com/alexsergivan/transliterator v1.0.1 // indirect
	github.com/bits-and-blooms/bitset v1.24.4 // indirect
	github.com/dal-go/record v0.1.0
	github.com/davecgh/go-spew v1.1.1 // indirect
	github.com/gosimple/unidecode v1.0.1 // indirect
	github.com/kr/pretty v0.3.1 // indirect
	github.com/mschoch/smat v0.2.0 // indirect
	github.com/pmezard/go-difflib v1.0.0 // indirect
	github.com/rogpeppe/go-internal v1.14.1 // indirect
	github.com/strongo/analytics v0.2.5 // indirect
	github.com/strongo/decimal v0.1.1 // indirect
	gopkg.in/check.v1 v1.0.0-20201130134442-10cb98267c6c // indirect
	gopkg.in/yaml.v3 v3.0.1 // indirect
)

replace github.com/dal-go/dalgo => ../../dal-go/dalgo

replace github.com/strongo/strongoapp => ../../strongo/strongoapp

replace github.com/sneat-co/sneat-go-core => ../sneat-go-core

replace github.com/dal-go/record => ../../dal-go/record

replace github.com/sneat-co/ext-contactus/backend => ../ext-contactus/backend
