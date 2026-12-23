// Package kitquiet tells the kit's programs that a performance test has the
// kit, so they stop monitor streams and put off background work.
//
// The test pool writes Path while such a job runs: the kit uptime, in seconds,
// at which quiet mode ends, then the job's name. The pool keeps moving that end
// a little ahead. When the job ends, crashes or loses its connection, quiet
// mode therefore ends by itself, and a restart of the kit clears the file.
package kitquiet

import (
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"
)

const (
	// Path is on a RAM disk, so a restart ends quiet mode.
	Path = "/run/fogcast/quiet"
	// readyPath holds the process number of the agent that obeys Path. The
	// pool reads it, because kit software without quiet mode ignores Path.
	readyPath = Path + "-ready"
	// MaxAheadSeconds bounds the end the pool may set. A later one is a
	// mistake that would leave the kit quiet, so it does not count.
	MaxAheadSeconds = 120

	uptimePath   = "/proc/uptime"
	maxFile      = 256
	maxNameRunes = 32
)

// Announce tells the pool that this process, the kit's agent, obeys quiet mode.
func Announce() error { return announce(readyPath) }

func announce(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	partial := path + ".tmp"
	if err := os.WriteFile(partial, []byte(strconv.Itoa(os.Getpid())+"\n"), 0o644); err != nil {
		return err
	}
	return os.Rename(partial, path)
}

// Job names the performance test that has the kit, or "" when there is none.
func Job() string { return job(Path, uptimePath) }

func job(path, uptimePath string) string {
	end, name, _ := strings.Cut(readSmall(path), " ")
	deadline, err := strconv.ParseFloat(strings.TrimSpace(end), 64)
	if err != nil {
		return ""
	}
	first, _, _ := strings.Cut(readSmall(uptimePath), " ")
	uptime, err := strconv.ParseFloat(first, 64)
	// The comparison is written so that NaN is not quiet.
	if err != nil || !(deadline > uptime && deadline <= uptime+MaxAheadSeconds) {
		return ""
	}
	name = strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) && r != unicode.ReplacementChar {
			return r
		}
		return -1
	}, name)
	if runes := []rune(name); len(runes) > maxNameRunes {
		name = string(runes[:maxNameRunes])
	}
	if name = strings.TrimSpace(name); name == "" {
		return "a test job"
	}
	return name
}

func readSmall(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxFile))
	if err != nil {
		return ""
	}
	return string(data)
}
