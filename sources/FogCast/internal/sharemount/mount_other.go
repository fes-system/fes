//go:build !linux

package sharemount

import "context"

// Mount is one share served at a local folder. Only Linux kits mount.
type Mount struct{ Dir string }

// MountShare is unavailable off Linux: a desktop mounts shares itself.
func MountShare(context.Context, Share, string) (*Mount, error) { return nil, ErrUnsupported }

// Close does nothing off Linux.
func (m *Mount) Close() error { return nil }

func detachStale(string) {}
