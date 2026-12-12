// SPDX-License-Identifier: GPL-3.0-or-later
package packagestore

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"errors"
	"io"
	"io/fs"

	"github.com/fes-system/fes/platform/embedded/tamago/block"
	"github.com/google/uuid"
)

const BootSeedPath = "FES/BOOTSEED.BIN"
const BootSeedBytes = 32

// RotateBootID commits the successor seed before publishing this boot's UUID.
// Called under the startup SD lease, before MENU contains the controller.
// The seed is independent of the bearer and supplies no general-purpose RNG.
func (s *Store) RotateBootID(ctx context.Context) (id uuid.UUID, err error) {
	if s == nil || ctx == nil {
		return uuid.Nil, ErrState
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err = ctx.Err(); err != nil {
		return uuid.Nil, err
	}
	if err = s.observe(); err != nil {
		return uuid.Nil, err
	}
	if !s.last.Active || !s.last.Prepared {
		return uuid.Nil, ErrState
	}
	defer func() {
		if observed := s.observe(); observed != nil {
			id, err = uuid.Nil, errors.Join(err, observed)
		}
	}()
	writer, ok := s.files.(interface {
		ReplaceFile(context.Context, string, []byte) error
	})
	if !ok {
		return uuid.Nil, block.ErrReadOnly
	}
	read := func() ([]byte, error) {
		f, err := s.files.Open(BootSeedPath)
		if err != nil {
			return nil, err
		}
		raw, err := io.ReadAll(io.LimitReader(f, BootSeedBytes+1))
		return raw, errors.Join(err, f.Close())
	}
	seed, err := read()
	defer clear(seed)
	if err != nil {
		return uuid.Nil, err
	}
	if len(seed) != BootSeedBytes || bytes.Equal(seed, make([]byte, BootSeedBytes)) {
		return uuid.Nil, fs.ErrInvalid
	}
	derive := func(label string) []byte {
		h := hmac.New(sha256.New, seed)
		h.Write([]byte(label))
		return h.Sum(nil)
	}
	next := derive("FES FogCast boot seed v1")
	defer clear(next)
	if err = ctx.Err(); err != nil {
		return uuid.Nil, err
	}
	s.invalidateCacheLocked()
	if err = writer.ReplaceFile(ctx, BootSeedPath, next); err != nil {
		return uuid.Nil, s.retire(err)
	}
	check, err := read()
	defer clear(check)
	if err != nil || !hmac.Equal(check, next) {
		return uuid.Nil, s.retire(errors.Join(err, errors.New("boot seed readback failed")))
	}
	digest := derive("FES FogCast boot UUID v1")
	defer clear(digest)
	copy(id[:], digest)
	id[6] = id[6]&15 | 0x40
	id[8] = id[8]&63 | 0x80
	return id, nil
}
