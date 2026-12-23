// SPDX-License-Identifier: GPL-3.0-or-later
package packagestore

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"

	"github.com/fes-system/fes/platform/embedded/fesos/block"
	"github.com/fes-system/fes/platform/embedded/fesos/ext4"
	"github.com/fes-system/fes/platform/embedded/fesos/fat"
)

const (
	// AgentProvisioningPath matches agentapi.ProvisioningPath on the boot FAT.
	AgentProvisioningPath = "FES/AGENT.JSN"
	// MaxAgentProvisioningBytes bounds FES/AGENT.JSN writes.
	MaxAgentProvisioningBytes = 8192
)

// ErrInvalidAgentProvisioning reports malformed FES/AGENT.JSN bytes.
var ErrInvalidAgentProvisioning = errors.New("package store: invalid agent provisioning record")

func validAgentProvisioning(raw []byte) bool {
	if len(raw) == 0 || len(raw) > MaxAgentProvisioningBytes {
		return false
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	start, err := d.Token()
	if err != nil || start != json.Delim('{') {
		return false
	}
	var targetID, token string
	var port uint16
	seen := make(map[string]bool, 3)
	for d.More() {
		key, err := d.Token()
		name, ok := key.(string)
		if err != nil || !ok || seen[name] {
			return false
		}
		seen[name] = true
		switch name {
		case "target_id":
			err = d.Decode(&targetID)
		case "token":
			err = d.Decode(&token)
		case "port":
			err = d.Decode(&port)
		default:
			return false
		}
		if err != nil {
			return false
		}
	}
	end, err := d.Token()
	if err != nil || end != json.Delim('}') {
		return false
	}
	if _, err := d.Token(); err != io.EOF {
		return false
	}
	return targetID != "" && token != "" && port != 0
}

// WriteAgentProvisioning persists FES/AGENT.JSN using the trusted filesystem's
// copy-on-write ReplaceFile. If FES/ does not exist yet on a fresh card, it
// creates FES via Mkdir and retries ReplaceFile. A filesystem without
// ReplaceFile is treated as read-only.
func (s *Store) WriteAgentProvisioning(ctx context.Context, data []byte) error {
	if s == nil || ctx == nil {
		return ErrState
	}
	if !validAgentProvisioning(data) {
		return ErrInvalidAgentProvisioning
	}
	data = bytes.Clone(data)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := s.observe(); err != nil {
		return err
	}
	if !s.last.Active || !s.last.Prepared {
		return ErrState
	}
	replacer, ok := s.files.(interface {
		ReplaceFile(context.Context, string, []byte) error
	})
	if !ok {
		return block.ErrReadOnly
	}

	s.invalidateCacheLocked()
	err := replacer.ReplaceFile(context.Background(), AgentProvisioningPath, data)
	if !errors.Is(err, fat.ErrMutation) && errors.Is(err, fs.ErrNotExist) {
		if mk, ok := s.files.(interface {
			Mkdir(context.Context, string) error
		}); ok {
			if mkErr := mk.Mkdir(context.Background(), "FES"); mkErr == nil || errors.Is(mkErr, fs.ErrExist) {
				err = replacer.ReplaceFile(context.Background(), AgentProvisioningPath, data)
			} else {
				err = mkErr
			}
		}
	}
	if observed := s.observe(); observed != nil {
		return errors.Join(err, observed)
	}
	if err != nil && !preferenceRefusal(err, block.ErrReadOnly, fat.ErrCapacity, fat.ErrNoSpace, ext4.ErrNoSpace, fs.ErrNotExist) {
		return s.retire(err)
	}
	return err
}
