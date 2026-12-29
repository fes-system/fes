package systems

import (
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/fes-system/fes/sources/software/protocol"
)

const defaultMaxSuggestedGameCount = 500

// FolderMatch describes an existing directory under a searched root matching a
// system's suggested folders, along with a bounded count of matching games.
type FolderMatch struct {
	Path      string
	RelPath   string
	GameCount int
}

var extraFolderAliases = map[protocol.System][]string{
	protocol.SystemMegaDrive:       {"Genesis", "MegaDrive", "MD"},
	protocol.SystemSNES:            {"SNES", "SFC"},
	protocol.SystemNES:             {"NES", "FC"},
	protocol.SystemGameBoy:         {"GB", "GameBoy"},
	protocol.SystemGameBoyColor:    {"GBC", "Game Boy Color"},
	protocol.SystemGBA:             {"GBA", "Game Boy Advance"},
	protocol.NDSPlatform:           {"NDS"},
	protocol.SystemSMS:             {"SMS", "MasterSystem"},
	protocol.SystemGameGear:        {"GameGear", "GG"},
	protocol.SystemPCE:             {"TGFX16", "PCE", "PC Engine"},
	protocol.SystemAtari2600:       {"Atari2600", "A2600"},
	protocol.SystemAtari7800:       {"Atari7800", "A7800"},
	protocol.SystemColecoVision:    {"ColecoVision", "Coleco"},
	protocol.SystemSG1000:          {"SG-1000", "SG1000"},
	protocol.SystemAtariLynx:       {"AtariLynx", "Lynx"},
	protocol.SystemWonderSwan:      {"WonderSwan", "WS"},
	protocol.SystemWonderSwanColor: {"WonderSwan Color", "WSC"},
	protocol.SystemIntellivision:   {"Intellivision"},
	"saturn":                       {"Saturn"},
	"psx":                          {"PSX", "PlayStation"},
	"arcade":                       {"Arcade", "_Arcade"},
	"zx81":                         {"ZX81", "ZX80", "TS1000", "TS1500", "Sinclair ZX81"},
	"spectrum":                     {"Spectrum", "ZXSpectrum", "ZX Spectrum", "ZX-Spectrum"},
	"atari-st":                     {"AtariST", "Atari ST", "ST"},
	"c64":                          {"C64", "Commodore 64", "Commodore64"},
	"amiga":                        {"Amiga", "Commodore Amiga", "Minimig"},
	"amiga-cd32":                   {"Amiga CD32", "AmigaCD32", "CD32"},
	"pcxt":                         {"PCXT", "PC-XT", "PC XT", "DOS", "AO486"},
}

var defaultComputerFamilies = []protocol.System{"zx81", "spectrum", "atari-st", "c64", "amiga", "pcxt"}

// computerFamilyLabels names the computer families, which the platform table
// does not list (their cores load their own media).
var computerFamilyLabels = map[protocol.System]string{
	"zx81": "ZX81", "spectrum": "ZX Spectrum", "atari-st": "Atari ST", "c64": "Commodore 64", "amiga": "Amiga", "pcxt": "PC/XT",
}

// Label is a system's display name ("Atari ST" for atari-st, "Master System"
// for sms), or "" when the system is not known here.
func Label(id protocol.System) string {
	if row, ok := Lookup(id); ok && row.Label != "" {
		return row.Label
	}
	return computerFamilyLabels[id]
}

// ComputerFamilies returns the ordered default computer-family system IDs for
// games-folder suggestions.
func ComputerFamilies() []protocol.System {
	return append([]protocol.System(nil), defaultComputerFamilies...)
}

// SuggestionSystems returns the systems games-folder suggestions look for:
// the computer families first, then every other system in the table that
// reads game files, in table order, so a kit's consoles and MiSTer ports get
// suggestions too.
func SuggestionSystems() []protocol.System {
	out := ComputerFamilies()
	seen := make(map[protocol.System]struct{}, len(out))
	for _, id := range out {
		seen[id] = struct{}{}
	}
	for _, row := range table {
		if len(row.Extensions) == 0 {
			continue
		}
		if _, ok := seen[row.PlatformID]; ok {
			continue
		}
		seen[row.PlatformID] = struct{}{}
		out = append(out, row.PlatformID)
	}
	return out
}

// SuggestedFolders returns deduplicated folder names (case-insensitively)
// ordered with any primary FolderAlias from the system table first, followed
// by canonical MiSTer/FES aliases and caller-supplied catalog suggestions.
func SuggestedFolders(system protocol.System, extra []string) []string {
	var out []string
	seen := make(map[string]struct{})
	add := func(name string) {
		trimmed := strings.TrimSpace(name)
		if trimmed == "" {
			return
		}
		key := strings.ToLower(trimmed)
		if _, ok := seen[key]; ok {
			return
		}
		seen[key] = struct{}{}
		out = append(out, trimmed)
	}
	if row, ok := Lookup(system); ok && row.FolderAlias != "" {
		add(row.FolderAlias)
	}
	for _, alias := range extraFolderAliases[system] {
		add(alias)
	}
	for _, s := range extra {
		add(s)
	}
	return out
}

// MatchExistingFolders inspects immediate subdirectories under rootDir and
// returns full paths whose names match SuggestedFolders(system, extra)
// case-insensitively. Missing or unreadable roots return nil.
func MatchExistingFolders(rootDir string, system protocol.System, extra []string) []string {
	entries, err := os.ReadDir(rootDir)
	if err != nil {
		return nil
	}
	suggestions := SuggestedFolders(system, extra)
	if len(suggestions) == 0 {
		return nil
	}
	byLower := make(map[string]string, len(entries))
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		lower := strings.ToLower(e.Name())
		if _, exists := byLower[lower]; !exists {
			byLower[lower] = filepath.Join(rootDir, e.Name())
		}
	}
	var matched []string
	for _, s := range suggestions {
		if path, ok := byLower[strings.ToLower(s)]; ok {
			matched = append(matched, path)
		}
	}
	return matched
}

// MatchSuggestedFolders inspects rootDir for existing immediate and nested
// directories (including MiSTer-style games/<folder> layouts and caller-supplied
// relative paths in extra) matching system case-insensitively, counting
// matching game files up to maxCount.
func MatchSuggestedFolders(rootDir string, system protocol.System, extra []string, extensions []string, maxCount int) []FolderMatch {
	return matchSuggestedFolders(osFolders{}, rootDir, system, extra, extensions, maxCount)
}

// folderReader lists folders and looks up paths. PlanFolder passes one that
// reads each folder once and stops waiting when its time runs out;
// MatchSuggestedFolders reads the disk directly.
type folderReader interface {
	ReadDir(dir string) ([]os.DirEntry, error)
	Stat(path string) (os.FileInfo, error)
}

type osFolders struct{}

func (osFolders) ReadDir(dir string) ([]os.DirEntry, error) { return os.ReadDir(dir) }
func (osFolders) Stat(path string) (os.FileInfo, error)     { return os.Stat(path) }

func matchSuggestedFolders(fsys folderReader, rootDir string, system protocol.System, extra []string, extensions []string, maxCount int) []FolderMatch {
	rootDir = strings.TrimSpace(rootDir)
	if rootDir == "" {
		return nil
	}
	rootInfo, err := fsys.Stat(rootDir)
	if err != nil || !rootInfo.IsDir() {
		return nil
	}
	if maxCount <= 0 {
		maxCount = defaultMaxSuggestedGameCount
	}
	candidates := buildSuggestedRelCandidates(SuggestedFolders(system, extra))
	if len(candidates) == 0 {
		return nil
	}
	extSet := normalizeExtensions(extensions)

	var matches []FolderMatch
	var seenInfos []os.FileInfo
	seenPaths := make(map[string]struct{})
	for _, segments := range candidates {
		absPath, relPath, info, ok := resolveRelDirCaseInsensitive(fsys, rootDir, segments)
		if !ok {
			continue
		}
		cleanAbs := filepath.Clean(absPath)
		if _, dup := seenPaths[cleanAbs]; dup {
			continue
		}
		same := false
		for _, prev := range seenInfos {
			if os.SameFile(prev, info) {
				same = true
				break
			}
		}
		if same {
			continue
		}
		seenPaths[cleanAbs] = struct{}{}
		seenInfos = append(seenInfos, info)
		count := countMatchingGames(fsys, cleanAbs, extSet, maxCount, 0)
		matches = append(matches, FolderMatch{
			Path:      cleanAbs,
			RelPath:   relPath,
			GameCount: count,
		})
	}
	sort.Slice(matches, func(i, j int) bool {
		if matches[i].GameCount != matches[j].GameCount {
			return matches[i].GameCount > matches[j].GameCount
		}
		if len(matches[i].RelPath) != len(matches[j].RelPath) {
			return len(matches[i].RelPath) < len(matches[j].RelPath)
		}
		return matches[i].Path < matches[j].Path
	})
	return matches
}

func buildSuggestedRelCandidates(suggestions []string) [][]string {
	var out [][]string
	seen := make(map[string]struct{})
	add := func(segments []string) {
		key := strings.ToLower(strings.Join(segments, "/"))
		if _, ok := seen[key]; ok {
			return
		}
		seen[key] = struct{}{}
		out = append(out, segments)
	}
	for _, raw := range suggestions {
		segs, ok := parseSafeRelSegments(raw)
		if !ok {
			continue
		}
		add(segs)
		if len(segs) == 1 && !strings.EqualFold(segs[0], "games") {
			add([]string{"games", segs[0]})
		}
	}
	return out
}

func parseSafeRelSegments(raw string) ([]string, bool) {
	s := strings.TrimSpace(raw)
	if s == "" || strings.ContainsRune(s, '\x00') {
		return nil, false
	}
	if strings.HasPrefix(s, "/") || strings.HasPrefix(s, `\`) {
		return nil, false
	}
	if len(s) >= 2 && s[1] == ':' {
		return nil, false
	}
	s = strings.ReplaceAll(s, `\`, "/")
	s = strings.TrimRight(s, "/")
	if s == "" {
		return nil, false
	}
	parts := strings.Split(s, "/")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p == "" || p == "." || p == ".." {
			return nil, false
		}
		out = append(out, p)
	}
	return out, len(out) > 0
}

func resolveRelDirCaseInsensitive(fsys folderReader, rootDir string, segments []string) (string, string, os.FileInfo, bool) {
	cur := rootDir
	actualSegs := make([]string, 0, len(segments))
	var lastInfo os.FileInfo
	for _, seg := range segments {
		entries, err := fsys.ReadDir(cur)
		if err != nil {
			return "", "", nil, false
		}
		var found string
		for _, e := range entries {
			if e.Type()&os.ModeSymlink != 0 || !e.IsDir() {
				continue
			}
			if strings.EqualFold(e.Name(), seg) {
				found = e.Name()
				break
			}
		}
		if found == "" {
			return "", "", nil, false
		}
		cur = filepath.Join(cur, found)
		info, err := fsys.Stat(cur)
		if err != nil || !info.IsDir() {
			return "", "", nil, false
		}
		lastInfo = info
		actualSegs = append(actualSegs, found)
	}
	if lastInfo == nil {
		return "", "", nil, false
	}
	return cur, strings.Join(actualSegs, "/"), lastInfo, true
}

func normalizeExtensions(extensions []string) map[string]struct{} {
	if len(extensions) == 0 {
		return nil
	}
	out := make(map[string]struct{}, len(extensions))
	for _, raw := range extensions {
		ext := strings.ToLower(strings.TrimSpace(raw))
		if ext == "" {
			continue
		}
		if !strings.HasPrefix(ext, ".") {
			ext = "." + ext
		}
		out[ext] = struct{}{}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func countMatchingGames(fsys folderReader, dir string, extSet map[string]struct{}, maxCount, depth int) int {
	if maxCount <= 0 {
		return 0
	}
	entries, err := fsys.ReadDir(dir)
	if err != nil {
		return 0
	}
	count := 0
	for _, e := range entries {
		name := e.Name()
		if name == "" || strings.HasPrefix(name, ".") || e.Type()&os.ModeSymlink != 0 {
			continue
		}
		if e.IsDir() {
			if depth < 2 {
				count += countMatchingGames(fsys, filepath.Join(dir, name), extSet, maxCount-count, depth+1)
				if count >= maxCount {
					return maxCount
				}
			}
			continue
		}
		if !e.Type().IsRegular() {
			continue
		}
		if len(extSet) > 0 {
			if _, ok := extSet[strings.ToLower(filepath.Ext(name))]; !ok {
				continue
			}
		}
		count++
		if count >= maxCount {
			return maxCount
		}
	}
	return count
}
