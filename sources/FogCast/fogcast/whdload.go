package fogcast

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/hiddengames"
	"github.com/fes-system/fes/sources/software/whdload"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/romsource"
)

// whdloadKickstarts are the images that WHDLoad knows by its own names, for
// the games that run on one of them.
var whdloadKickstarts = map[string]string{
	"33180.A500":  kickstart12,
	"34005.A500":  kickstart13,
	"40063.A600":  kickstart31A600,
	"40068.A1200": kickstart31A1200,
	"40068.A4000": kickstart31A4000,
}

// whdloadFileMax bounds the files in a BIOS folder that are searched for
// WHDLoad. Its distribution archive is a few MiB.
const whdloadFileMax = 16 << 20

// startsWHDLoad reports whether the package can start a WHDLoad package: an
// Amiga with a hard disk.
func startsWHDLoad(descriptor corepackage.Descriptor) bool {
	_, amiga := amigaKickstartsFor(descriptor.Core.ID)
	return amiga && protocol.DeclaresAtaDisk(descriptor)
}

// runsWHDLoad reports whether the package can also run it. The Kickstart 1.3 of
// the plain Amiga can't.
func runsWHDLoad(descriptor corepackage.Descriptor) bool {
	return startsWHDLoad(descriptor) && !whdloadFailsOn(descriptor.Core.ID)
}

// whdloadFailsOn reports whether coreID is an Amiga that no WHDLoad game runs
// on.
func whdloadFailsOn(coreID string) bool {
	return hiddengames.WHDLoadFailsOn(coreID)
}

// needsGuardRAM reports whether the package's image takes whdload.GuardRAM: an
// A4000 with a 68040. The others' images stay as they are, and with them the
// games' saves.
func needsGuardRAM(descriptor corepackage.Descriptor) bool {
	return strings.TrimSuffix(descriptor.Core.ID, "-ntsc") == "fes.amiga-4000-fast"
}

// whdloadModels are the Amigas to suggest for WHDLoad, best first. A package
// names every model just "Amiga".
var whdloadModels = []struct{ corePrefix, name string }{
	{"fes.amiga-1200", "Amiga 1200"},
	{"fes.amiga-4000", "Amiga 4000"},
	{"fes.amiga-600", "Amiga 600"},
	{"fes.amiga-500plus", "Amiga 500 Plus"},
}

// installedWHDLoadModel is the name of the best installed model that runs
// WHDLoad, or "".
func (s *Service) installedWHDLoadModel(ctx context.Context) string {
	cores, err := s.KitHostCores(ctx)
	if err != nil {
		return ""
	}
	for _, model := range whdloadModels {
		for _, core := range cores {
			if !strings.HasPrefix(core.CoreID, model.corePrefix) || core.Block == "Hardware unavailable" {
				continue
			}
			if pkg, err := s.installedCoreInspection(ctx, core.PackageID); err == nil && runsWHDLoad(pkg.Descriptor) {
				return model.name
			}
		}
	}
	return ""
}

// isWHDLoadPackage reports whether a prepared file with extension is one. The
// scan lists a zip as a whole only when it holds a WHDLoad game's files; from
// any other zip it takes the one disk or archive inside.
func isWHDLoadPackage(extension string) bool {
	return slices.Contains(whdloadExtensions, extension)
}

var whdloadExtensions = append([]string{"zip"}, whdload.ArchiveExtensions...)

// importWHDLoadGame makes a hard disk that boots into the game in prepared,
// with WHDLoad and the Kickstart the game runs on from the BIOS folders of
// the game's system, and stores it as core media.
func (s *Service) importWHDLoadGame(ctx context.Context, prepared *romsource.Prepared, system protocol.System, descriptor corepackage.Descriptor) (catalog.CoreMedia, error) {
	if !runsWHDLoad(descriptor) {
		use := "Use the Amiga 1200, which Get More can install."
		if name := s.installedWHDLoadModel(ctx); name != "" {
			use = "Use the installed " + name + "."
		}
		return catalog.CoreMedia{}, whdloadError("WHDLoad games can't start on this Amiga. "+use, nil)
	}
	reader, err := prepared.Open()
	if err != nil {
		return catalog.CoreMedia{}, err
	}
	defer reader.Close() // the image takes the game's files from it
	game, err := whdload.Open(reader, prepared.Content.Size)
	if err != nil {
		return catalog.CoreMedia{}, whdloadError(whdloadUnreadable, err)
	}
	files, err := s.whdloadSystemFiles(game, s.SystemBIOSFolders(system))
	if err != nil && s.awaitShareBIOS(ctx) {
		files, err = s.whdloadSystemFiles(game, s.SystemBIOSFolders(system))
	}
	if err != nil {
		return catalog.CoreMedia{}, err
	}
	if needsGuardRAM(descriptor) {
		files = append(files, whdload.GuardRAM)
	}
	image, err := game.Image(files)
	if err != nil {
		return catalog.CoreMedia{}, whdloadError(whdloadNoImage, err)
	}
	temporary, err := os.CreateTemp(s.storageDir, "fogcast-whdload-*")
	if err != nil {
		return catalog.CoreMedia{}, canonicalError(protocol.CodeInternal, safeContextError(err))
	}
	// Without its name the file goes when it is closed, also in a crash. A
	// system that keeps an open file's name removes it at the end.
	if os.Remove(temporary.Name()) != nil {
		defer os.Remove(temporary.Name())
	}
	defer temporary.Close()
	if err := image.Write(temporary); err != nil {
		return catalog.CoreMedia{}, whdloadError(whdloadNoImage, err)
	}
	if err := ctx.Err(); err != nil {
		return catalog.CoreMedia{}, err
	}
	media, _, err := s.ImportHardDiskMedia(ctx, image.Size(), io.NewSectionReader(temporary, 0, image.Size()))
	return media.CoreMedia, err
}

// whdloadSystemFiles is WHDLoad and one of the Kickstarts that game runs on,
// from dirs. Only that one goes on the image: the image, and with it the
// game's saves, then stays the same when other ROMs join the folder.
func (s *Service) whdloadSystemFiles(game *whdload.Game, dirs []string) ([]whdload.SystemFile, error) {
	var system whdload.System
	var roms []amigaROM
	for _, dir := range dirs {
		roms = append(roms, amigaROMs(dir)...)
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if !strings.HasPrefix(entry.Name(), ".") {
				// A file that can't be read is not the one wanted here.
				_ = addWHDLoadFile(&system, filepath.Join(dir, entry.Name()))
			}
		}
	}
	if system.Loader == nil {
		return nil, whdloadError("WHDLoad is missing. Put WHDLoad_usr.lha from whdload.de in the BIOS folder of your Amiga games.", nil)
	}
	files := []whdload.SystemFile{{Path: "C/WHDLoad", Data: system.Loader}}
	names, err := game.Kickstarts()
	if err != nil {
		return nil, whdloadError(whdloadUnreadable, err)
	}
	known := slices.DeleteFunc(slices.Clone(names), func(name string) bool { return whdloadKickstarts[name] == "" })
	if len(known) == 0 {
		return files, nil // it needs none, or WHDLoad says what is missing
	}
	missing := ""
	for _, name := range known {
		i := slices.IndexFunc(roms, func(r amigaROM) bool { return r.sum == whdloadKickstarts[name] })
		table := system.Tables[name]
		if i >= 0 && table != nil {
			data, err := roms[i].data()
			if err != nil {
				continue
			}
			kick := "Devs/Kickstarts/kick" + name
			return append(files, whdload.SystemFile{Path: kick, Data: data}, whdload.SystemFile{Path: kick + ".RTB", Data: table}), nil
		}
		if missing == "" {
			missing = "the Kickstart kick" + name
			if i >= 0 {
				missing = "kick" + name + ".RTB, which is in skick346.lha from aminet.net"
			}
		}
	}
	return nil, whdloadError(fmt.Sprintf("This game needs %s. Put it in the BIOS folder of your Amiga games.", missing), nil)
}

func addWHDLoadFile(system *whdload.System, path string) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > whdloadFileMax {
		return err
	}
	return system.Add(filepath.Base(path), file, info.Size())
}

// whdloadError refuses a game in words the player gets to read. The message
// holds no text from the game's file or the system: that goes in cause.
func whdloadError(message string, cause error) error {
	return &protocol.APIError{Code: protocol.CodeBadRequest, Phase: "admission", ForUser: true, Message: message, Cause: safeContextError(cause)}
}

const (
	whdloadUnreadable = "This WHDLoad game can't be read. Its file may be damaged."
	whdloadNoImage    = "FES can't make a hard disk for this WHDLoad game. It may be too large or damaged."
)
