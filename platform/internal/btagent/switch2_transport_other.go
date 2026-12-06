//go:build !linux

package btagent

import (
	"context"
	"errors"
	"time"
)

func dialSwitch2L2CAP(ctx context.Context, adapterMAC, deviceMAC, addrType string, timeout time.Duration) (switch2Conn, string, error) {
	return nil, "", errors.New("switch2 BLE transport unsupported on this platform")
}

func openSwitch2UInputGamepad(path string) (switch2Gamepad, error) {
	return nil, errors.New("switch2 uinput unsupported on this platform")
}
