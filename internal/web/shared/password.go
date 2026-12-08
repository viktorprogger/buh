package shared

import (
	"errors"
)

const MinPasswordLength = 8

var (
	ErrPasswordRequired = errors.New("password: required fields")
	ErrPasswordTooShort = errors.New("password: too short")
	ErrPasswordMismatch = errors.New("password: confirmation mismatch")
	ErrPasswordCurrent  = errors.New("password: current password rejected")
	ErrPasswordUpdate   = errors.New("password: update failed")
)

// ChangePassword validates the submitted form, verifies the current credential,
// and updates it only after all validation and verification succeeds.
func ChangePassword(current, next, confirmation string, verify func(string) error, update func(string) error) error {
	switch {
	case current == "" || next == "" || confirmation == "":
		return ErrPasswordRequired
	case len([]rune(next)) < MinPasswordLength:
		return ErrPasswordTooShort
	case next != confirmation:
		return ErrPasswordMismatch
	}
	if err := verify(current); err != nil {
		return ErrPasswordCurrent
	}
	if err := update(next); err != nil {
		return ErrPasswordUpdate
	}
	return nil
}
