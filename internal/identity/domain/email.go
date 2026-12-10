package domain

import (
	"net/mail"
	"strings"
)

// LoginEmail нормализует адрес для локального входа. Привязка OIDC по-прежнему определяется issuer и subject.
func LoginEmail(raw string) (string, error) {
	email := strings.ToLower(strings.TrimSpace(raw))
	if len(email) > 254 || strings.Count(email, "@") != 1 {
		return "", ErrInvalid
	}
	address, err := mail.ParseAddress(email)
	if err != nil || address.Address != email {
		return "", ErrInvalid
	}
	return email, nil
}
