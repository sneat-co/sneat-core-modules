// Copyright 2026 Sneat.app

package facade4sso

import "errors"

var (
	ErrNotFound        = errors.New("SSO record not found")
	ErrInvalidInput    = errors.New("invalid SSO input")
	ErrForbidden       = errors.New("SSO operation is forbidden")
	ErrInvalidFlow     = errors.New("invalid or expired SSO flow")
	ErrDomainClaimed   = errors.New("SSO domain is already claimed by another space")
	ErrIdentityClaimed = errors.New("external identity is already linked to another user")
	// ErrAccountEmailUnconfirmed is shown to the person who signs in.
	ErrAccountEmailUnconfirmed = errors.New("an account with this email already exists, but its email address is not confirmed; reset its password using the link we email you, then sign in with your company again")
)
