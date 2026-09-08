// Copyright 2026 Sneat.app

package facade4sso

import (
	"fmt"
	"net/mail"
	"strings"
)

func EmailDomain(email string) (string, error) {
	email = strings.TrimSpace(email)
	address, err := mail.ParseAddress(email)
	if err != nil || !strings.EqualFold(address.Address, email) {
		return "", fmt.Errorf("%w: enter a valid work email", ErrInvalidInput)
	}
	_, domain, ok := strings.Cut(address.Address, "@")
	domain = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(domain), "."))
	if !ok || domain == "" || !strings.Contains(domain, ".") || strings.ContainsAny(domain, " /\\") {
		return "", fmt.Errorf("%w: enter a valid work email", ErrInvalidInput)
	}
	return domain, nil
}

func NormalizeDomain(value string) (string, error) {
	value = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(value), "."))
	if value == "" || strings.Contains(value, "@") {
		return "", fmt.Errorf("%w: enter an email domain, not an email address", ErrInvalidInput)
	}
	return EmailDomain("admin@" + value)
}
