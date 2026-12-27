//go:build !linux

package usbgames

import "errors"

func detach(string) error { return errors.New("USB games drives are mounted only on Linux kits") }
