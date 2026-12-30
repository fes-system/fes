package systems

import (
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/fes-system/fes/sources/software/protocol"
)

// biosAliases are names of BIOS folders beyond the games folders' names.
var biosAliases = map[protocol.System][]string{
	protocol.SystemNES:      {"FDS", "Famicom Disk System"},
	protocol.ArcadePlatform: {"MAME devices"},
	"svi328":                {"Spectravideo", "SVI", "SVI-328"},
}

// IsBIOSFolderName reports whether a folder called name holds BIOS files.
func IsBIOSFolderName(name string) bool {
	key := folderKey(name)
	return key == "bios" || key == "bioses"
}

// IsCollectionFolderName reports whether a folder called name holds a games
// folder for each system.
func IsCollectionFolderName(name string) bool { return isCollectionFolder(name) }

// SortBIOSFolder says whose BIOS files each folder in dir holds, by the
// folder's name as games folders are matched. dir is a BIOS folder shared by
// many systems (BIOS/PSX, BIOS/Neo Geo). A folder without a system's name may
// be a maker's (Sinclair/ZX81), so the folders in it are matched too. A
// system's folder comes before the folders inside it, which count as well
// (C64/C64 Forever). readDir is os.ReadDir, or a caller's own.
func SortBIOSFolder(dir string, readDir func(string) ([]os.DirEntry, error)) (map[protocol.System][]string, error) {
	entries, err := readDir(dir)
	if err != nil {
		return nil, err
	}
	out := map[protocol.System][]string{}
	add := func(path string) bool {
		owners := biosFolderSystems(filepath.Base(path))
		if len(owners) == 0 {
			return false
		}
		paths := []string{path}
		inside, _ := readDir(path)
		for _, name := range folderNames(inside) {
			paths = append(paths, filepath.Join(path, name))
		}
		for _, system := range owners {
			out[system] = append(out[system], paths...)
		}
		return true
	}
	for _, name := range folderNames(entries) {
		path := filepath.Join(dir, name)
		if add(path) {
			continue
		}
		inside, _ := readDir(path)
		for _, name := range folderNames(inside) {
			add(filepath.Join(path, name))
		}
	}
	return out, nil
}

func folderNames(entries []os.DirEntry) []string {
	var names []string
	for _, e := range entries {
		if e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
			names = append(names, e.Name())
		}
	}
	return names
}

func biosFolderSystems(name string) []protocol.System {
	var out []protocol.System
	add := func(system protocol.System, aliases []string) {
		if !slices.Contains(out, system) && slices.ContainsFunc(aliases, func(alias string) bool { return sameFolder(name, alias) }) {
			out = append(out, system)
		}
	}
	for _, system := range SuggestionSystems() {
		add(system, SuggestedFolders(system, biosAliases[system]))
	}
	add("svi328", biosAliases["svi328"])
	return out
}
