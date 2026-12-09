//go:build !darwin || !cgo

package keychain

import "errors"

var errUnavailable = errors.New("This build cannot access macOS Keychain. On macOS, build Relay with cgo enabled.")

func Available() bool { return false }

func Add(_, _ string) error { return errUnavailable }

func Read(_ string) (string, error) { return "", errUnavailable }

func Remove(_ string) error { return errUnavailable }
