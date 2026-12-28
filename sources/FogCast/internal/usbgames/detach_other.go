//go:build !linux

package usbgames

import "errors"

var errLinuxOnly = errors.New("USB games drives are mounted only on Linux kits")

func detach(string) error { return errLinuxOnly }

func bind(string, string) error { return errLinuxOnly }
