//go:build linux

package main

import (
	"errors"
	"fmt"
	"os/exec"

	"github.com/fes-system/fes/sources/software/appliance/blockprobe"
)

// helperDamaged is the exit code of fes-kit-data for a damaged data partition.
const helperDamaged = 5

// storeFaultLimit is how many starts in a row must find the data partition
// damaged. A disk that only stalls gets the usual retries first.
const storeFaultLimit = 3

// storeFaults remembers failed starts across the supervisor's retries. After
// storeFaultLimit of them the kit runs the image's factory software without the
// data partition until its next start. Failed hash, signature and identity
// checks are never counted: they keep blocking the start.
type storeFaults struct {
	count int
	last  error
}

func (f *storeFaults) note(err error) error {
	if f.count >= storeFaultLimit {
		return err
	}
	if storeDamaged(err) {
		f.count, f.last = f.count+1, err
	} else {
		f.count, f.last = 0, nil
	}
	return err
}

// damage returns the reason to run without the data partition, or nil.
func (f *storeFaults) damage() error {
	if f.count < storeFaultLimit {
		return nil
	}
	return fmt.Errorf("data partition is damaged; running the factory software of this image: %v", f.last)
}

func storeDamaged(err error) bool {
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return exit.ExitCode() == helperDamaged
	}
	return blockprobe.MediaFault(err)
}
