// SPDX-License-Identifier: GPL-3.0-or-later
package packagestore

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"testing/fstest"

	"github.com/google/uuid"
)

func TestBootSeedCommittedBeforeUse(t *testing.T) {
	for _, failure := range []string{"", "absent", "truncated", "write", "readback"} {
		t.Run(failure, func(t *testing.T) {
			files := fstest.MapFS{BootSeedPath: &fstest.MapFile{Data: bytes.Repeat([]byte{21}, BootSeedBytes)}}
			switch failure {
			case "absent":
				delete(files, BootSeedPath)
			case "truncated":
				files[BootSeedPath].Data = []byte{1}
			}
			l := lease()
			f := &preferenceFiles{trackedFS: &trackedFS{base: files, lease: l}}
			f.replace = func(path string, data []byte) error {
				if path != BootSeedPath {
					t.Fatal("wrong destination")
				}
				if failure == "write" {
					return errors.New("flush failed")
				}
				if failure != "readback" {
					files[path] = &fstest.MapFile{Data: bytes.Clone(data)}
				}
				return nil
			}
			var prev uuid.UUID
			for range 2 {
				store, err := New(f, l)
				if err != nil {
					t.Fatal(err)
				}
				id, err := store.RotateBootID(context.Background())
				if failure != "" {
					if err == nil || id != uuid.Nil {
						t.Fatalf("failed rotation published %v", id)
					}
					return
				}
				if err != nil || id == uuid.Nil || prev == id || id.Version() != 4 || id.Variant() != uuid.RFC4122 {
					t.Fatalf("boot UUID %v after %v: %v", id, prev, err)
				}
				prev = id
			}
		})
	}
}
