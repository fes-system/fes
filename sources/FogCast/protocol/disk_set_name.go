package protocol

import (
	"cmp"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

var diskSetNameRE = regexp.MustCompile(`(?i)\s*\(\s*(?:disk|disc|tape)\s*(\d{1,2})(?:\s*of\s*(\d{1,2}))?\s*\)`)

// DiskSetPosition reads a set file name such as "Game (Disk 1 of 2).d64" or
// "Game (Disk 2).st". Files of one set share key, the lower-case name with
// the disk tag taken out. count is 0 when the name does not give it. ok is
// false for a name with no disk tag, or with disk 0 or a disk past its count.
func DiskSetPosition(name string) (key string, index, count int, ok bool) {
	loc := diskSetNameRE.FindStringSubmatchIndex(name)
	if loc == nil {
		return "", 0, 0, false
	}
	index, _ = strconv.Atoi(name[loc[2]:loc[3]])
	if loc[4] >= 0 {
		count, _ = strconv.Atoi(name[loc[4]:loc[5]])
	}
	if index < 1 || (count > 0 && index > count) {
		return "", 0, 0, false
	}
	key = strings.ToLower(name[:loc[0]] + name[loc[1]:])
	return key, index, count, true
}

var (
	lastBracketRE = regexp.MustCompile(`\(([^()]*)\)[^()]*$`)
	countedDiskRE = regexp.MustCompile(`(?i)\b(?:disk|disc|tape)\s*(?:\d{1,2}(?:\s*of\s*\d{1,2})?|[a-z])$`)
	startDiskRE   = regexp.MustCompile(`(?i)\b(?:boot|start[- ]?up|program|main|master|system|game)\b`)
)

// diskNameRank sorts a game's disks by what their names say: "(Boot Disk)" or
// "(Program Disk)" starts the game, then come "(Disk 1)" or "(Disk A)", then
// "(Data Disk)" and every other name.
func diskNameRank(name string) int {
	part := strings.TrimSuffix(name, path.Ext(name))
	bracket := lastBracketRE.FindStringSubmatch(part)
	if bracket != nil {
		part = strings.TrimSpace(bracket[1])
	}
	switch {
	case countedDiskRE.MatchString(part):
		return 1
	case bracket != nil && startDiskRE.MatchString(part):
		return 0
	}
	return 2
}

// CompareDiskNames orders the file names of a game's disks, the one it starts
// from first.
func CompareDiskNames(a, b string) int {
	return cmp.Or(cmp.Compare(diskNameRank(a), diskNameRank(b)), compareNumbered(strings.ToLower(a), strings.ToLower(b)))
}

var digitsRE = regexp.MustCompile(`\d+|\D+`)

// compareNumbered compares two names with the numbers in them as numbers.
func compareNumbered(a, b string) int {
	return slices.CompareFunc(digitsRE.FindAllString(a, -1), digitsRE.FindAllString(b, -1), func(x, y string) int {
		m, errX := strconv.ParseUint(x, 10, 64)
		n, errY := strconv.ParseUint(y, 10, 64)
		if errX == nil && errY == nil {
			return cmp.Compare(m, n)
		}
		return cmp.Compare(x, y)
	})
}
