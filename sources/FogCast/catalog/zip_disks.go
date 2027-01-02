package catalog

import (
	"archive/zip"
	pathpkg "path"
	"slices"
	"strings"

	"github.com/fes-system/fes/sources/software/protocol"
)

// diskImageExtensions are the types of files that are one disk of a game that
// may come on several.
var diskImageExtensions = []string{".adf", ".ipf", ".d64", ".st"}

func holdsDiskImages(extensions map[string]struct{}) bool {
	return slices.ContainsFunc(diskImageExtensions, func(e string) bool { _, ok := extensions[e]; return ok })
}

// ZIPMemberName is a zip member's own name, without its folders.
func ZIPMemberName(f *zip.File) string {
	return pathpkg.Base(strings.ReplaceAll(f.Name, `\`, "/"))
}

// ZIPDisks are the disks of one game among a zip's files with extension, the
// one it starts from first. There are none when extension is no disk image, or
// for more disks than a game's set holds.
func ZIPDisks(files []*zip.File, extension string) []*zip.File {
	extension = strings.ToLower(extension)
	if !slices.Contains(diskImageExtensions, extension) {
		return nil
	}
	var disks []*zip.File
	for _, f := range files {
		name := ZIPMemberName(f)
		// macOS adds "._" files that carry the image's own name.
		if f.FileInfo().Mode().IsRegular() && !strings.HasPrefix(name, ".") && strings.ToLower(pathpkg.Ext(name)) == extension {
			disks = append(disks, f)
		}
	}
	if len(disks) > MaxCoreEntryDisks {
		return nil
	}
	slices.SortStableFunc(disks, func(a, b *zip.File) int { return protocol.CompareDiskNames(ZIPMemberName(a), ZIPMemberName(b)) })
	return disks
}
