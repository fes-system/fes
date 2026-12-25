package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/fes-system/fes/sources/software/internal/atomicwrite"
	"github.com/fes-system/fes/sources/software/internal/discovery"
)

// loadOrCreateTargetID returns the kit's stable node id. The persisted
// target-id file is that id. This does not mint a second identifier.
func loadOrCreateTargetID(path, configured string) (string, error) {
	if configured != "" {
		if !discovery.ValidID(configured) {
			return "", errors.New("configured target ID is invalid")
		}
		return configured, nil
	}
	data, err := os.ReadFile(path)
	// A power cut soon after the first start can leave the file with its name
	// but no content. It holds no ID to keep, so make one as on a new card.
	if err == nil && len(data) == 0 && emptyRegularFile(path) {
		err = os.ErrNotExist
	}
	if err == nil {
		id := strings.TrimSuffix(string(data), "\n")
		if !discovery.ValidID(id) {
			return "", errors.New("persisted target ID is invalid")
		}
		return id, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("read persisted target ID: %w", err)
	}
	id, err := discovery.NewID()
	if err != nil {
		return "", err
	}
	if err := persistTargetID(path, id); err != nil {
		return "", err
	}
	return id, nil
}

func persistTargetID(path, id string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("create target identity directory: %w", err)
	}
	if err := atomicwrite.WriteFile(path, []byte(id+"\n"), 0o600); err != nil {
		return fmt.Errorf("write target identity: %w", err)
	}
	return nil
}

// emptyRegularFile reports a file of exactly 0 bytes. A link is not followed.
func emptyRegularFile(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.Mode().IsRegular() && info.Size() == 0
}
