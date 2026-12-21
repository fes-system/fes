// Command kit-software-notices regenerates licenses/kit-software-notices.txt,
// the third-party licence notice every kit software bundle ships at
// share/licenses/THIRD_PARTY_NOTICES.txt. It lists every Go module the kit
// binaries link on each kit architecture, the Go toolchain, licence notices
// nested inside linked modules, third-party data embedded in the Go binaries,
// and the C and C++ code compiled into the bundle's native executables, and
// copies each one's licence files verbatim. A module with no licence file fails. A test keeps the committed
// file equal to this output, so a dependency change must regenerate it:
//
//	go run ./cmd/kit-software-notices   (from the FogCast module root)
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

type module struct {
	Path    string
	Version string
	Dir     string
	Replace *module
}

type listedPackage struct {
	ImportPath string
	Module     *module
}

type component struct {
	name string
	// note, when set, is printed under the name before the files.
	note  string
	files []string
}

// kitPackages are the Go commands a kit software bundle carries.
var kitPackages = []string{"./cmd/mister-agent", "./cmd/fogcast-api", "./cmd/fogcast-tenfoot"}

// kitArches are the GOARCH values of the DE10 and DE25 kits.
var kitArches = []string{"arm", "arm64"}

// nestedNotice is a licence a module keeps outside its root, required when a
// linked package's import path starts with prefix. file is relative to the
// module directory.
type nestedNotice struct {
	module, prefix, file string
}

// nestedNotices are licences the module-root scan cannot see.
var nestedNotices = []nestedNotice{
	// Go Regular and Go Bold, linked by fogcast-tenfoot, carry the Bigelow &
	// Holmes font licence beside the TTF sources.
	{module: "golang.org/x/image", prefix: "golang.org/x/image/font/gofont/", file: "font/gofont/ttfs/README"},
}

// extraComponents are third-party works outside the Go module graph, with
// paths relative to the FogCast module root: C and C++ compiled into the
// bundle's native executables, and third-party data embedded in the Go
// binaries (config/hil-go-consumers.json lists every embedded file). FES's own
// embedded data is first-party and not listed.
var extraComponents = []component{
	{name: "toml11 (compiled into mister-runtime)", files: []string{"../libmister-runtime/third_party/toml11/LICENSE"}},
	{name: "GNU C Library 2.32 (statically linked into pc386-native-capture-reader)", files: []string{
		"licenses/glibc-2.32/COPYING.LIB", "licenses/glibc-2.32/LICENSES"}},
	{name: "MAME Neo Geo set table and decryption (compiled into fogcast-api)", files: []string{"third_party/mameneogeo/LICENSE"}},
	{name: "SDL_GameControllerDB (embedded in fogcast-tenfoot)", files: []string{"ui/controller/gamecontrollerdb.LICENSE"}},
	{name: "Press Start 2P font (embedded in fogcast-tenfoot)", files: []string{"ui/gfx/fonts/PressStart2P-OFL.txt"}},
	{name: "VT323 font (embedded in fogcast-tenfoot)", files: []string{"ui/gfx/fonts/VT323-OFL.txt"}},
	// GPL-3.0 section 6(a): the tape's complete corresponding source travels
	// with it. The source is unmodified upstream and converted with ZXText2P.
	{name: "aritm ZX81 tape by Mikael O. Bonnier (embedded in fogcast-kit)", note: aritmSourceNote, files: []string{
		"internal/zx81tapes/licenses/aritm-GPL-3.0.txt", "internal/zx81tapes/source/aritm-zx81.bas"}},
	{name: "character-display ZX81 tape by maziac (embedded in fogcast-kit)", files: []string{"internal/zx81tapes/licenses/character-display-MIT.txt"}},
}

const aritmSourceNote = `The complete corresponding source, aritm-zx81.bas, follows its licence. It is
unmodified from https://github.com/mobluse/aritmjs at commit
863e12a32830722acc041359a611cf364f97ea04. The embedded aritm.p is built from it
with ZXText2P 1.00 by Chris Cowley (zxtext2p.c SHA-256
09626ebd2e6c2b8d69c786380af4e672ca2fcaca889e9136acca792a6f513453):

    cc -O2 zxtext2p.c -lm -o zxtext2p
    ./zxtext2p -o aritm.p aritm-zx81.bas`

const noticePath = "licenses/kit-software-notices.txt"

func main() {
	output := flag.String("o", noticePath, "notice file to write, relative to the FogCast module root")
	flag.Parse()
	text, err := build(".", kitArches, kitPackages, nestedNotices, extraComponents)
	if err == nil {
		err = writeAtomic(*output, text)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "kit-software-notices: %v\n", err)
		os.Exit(1)
	}
}

// build runs from root, the FogCast module root, which package and
// component paths are relative to.
func build(root string, arches, packages []string, nested []nestedNotice, extras []component) ([]byte, error) {
	modules := map[string]module{}
	linked := map[string]bool{}
	for _, arch := range arches {
		listed, imports, err := goList(root, arch, packages)
		if err != nil {
			return nil, err
		}
		for _, m := range listed {
			modules[m.Path] = m
		}
		for _, path := range imports {
			linked[path] = true
		}
	}
	if len(modules) == 0 {
		return nil, errors.New("go list reported no modules")
	}
	goroot, err := goEnv("GOROOT")
	if err != nil {
		return nil, err
	}
	components := []component{{name: "Go standard library and runtime", files: []string{filepath.Join(goroot, "LICENSE")}}}
	paths := make([]string, 0, len(modules))
	for path := range modules {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	for _, path := range paths {
		m := modules[path]
		files, err := licenceFiles(m.Dir, m.Replace != nil || m.Version == "")
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		for _, n := range nested {
			if n.module == path && linksPrefix(linked, n.prefix) {
				files = append(files, filepath.Join(m.Dir, n.file))
			}
		}
		name := path
		if m.Version != "" {
			name += " " + m.Version
		}
		components = append(components, component{name: name, files: files})
	}
	for _, c := range extras {
		files := make([]string, len(c.files))
		for i, file := range c.files {
			files[i] = filepath.Join(root, file)
		}
		components = append(components, component{name: c.name, note: c.note, files: files})
	}
	var b bytes.Buffer
	b.WriteString("Third-party software in this FES kit software bundle\n\n")
	b.WriteString("Each component below is followed by its licence text, copied verbatim, and\n")
	b.WriteString("by its source where its licence requires the source to travel with it.\n")
	for _, c := range components {
		fmt.Fprintf(&b, "\n%s\n%s\n", strings.Repeat("=", 78), c.name)
		if c.note != "" {
			fmt.Fprintf(&b, "\n%s\n", c.note)
		}
		for _, file := range c.files {
			data, err := os.ReadFile(file)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", c.name, err)
			}
			if len(bytes.TrimSpace(data)) == 0 {
				return nil, fmt.Errorf("%s: empty file %s", c.name, filepath.Base(file))
			}
			fmt.Fprintf(&b, "\n--- %s ---\n\n", filepath.Base(file))
			// Trailing spaces carry no licence text and fail the repository's
			// whitespace check, so each line is written without them.
			for _, line := range strings.Split(strings.TrimRight(string(data), "\n"), "\n") {
				b.WriteString(strings.TrimRight(line, " \t\r"))
				b.WriteString("\n")
			}
		}
	}
	return b.Bytes(), nil
}

func linksPrefix(linked map[string]bool, prefix string) bool {
	for path := range linked {
		if strings.HasPrefix(path, prefix) {
			return true
		}
	}
	return false
}

// goList returns the modules and the import paths of every non-standard
// package the given commands link for one kit architecture.
func goList(root, arch string, packages []string) ([]module, []string, error) {
	args := append([]string{"list", "-deps", "-json=ImportPath,Module"}, packages...)
	cmd := exec.Command("go", args...)
	cmd.Dir = root
	env := os.Environ()
	env = append(env, "GOOS=linux", "GOARCH="+arch, "CGO_ENABLED=0")
	cmd.Env = env
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, nil, fmt.Errorf("go list for %s: %w", arch, err)
	}
	var modules []module
	var imports []string
	decoder := json.NewDecoder(bytes.NewReader(out))
	for {
		var p listedPackage
		if err := decoder.Decode(&p); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return nil, nil, err
		}
		if p.Module == nil {
			continue // standard library
		}
		m := *p.Module
		if m.Replace != nil {
			m.Dir = m.Replace.Dir
		}
		if m.Dir == "" {
			return nil, nil, fmt.Errorf("%s has no module directory", m.Path)
		}
		modules = append(modules, m)
		imports = append(imports, p.ImportPath)
	}
	return modules, imports, nil
}

func goEnv(name string) (string, error) {
	out, err := exec.Command("go", "env", name).Output()
	if err != nil {
		return "", fmt.Errorf("go env %s: %w", name, err)
	}
	value := strings.TrimSpace(string(out))
	if value == "" {
		return "", fmt.Errorf("go env %s is empty", name)
	}
	return value, nil
}

// licenceFiles returns a module's licence files. A first-party module built
// from this checkout (the main module or a local replace) has its licence at
// the repository root, so the search walks up to the nearest directory that
// has one.
func licenceFiles(dir string, local bool) ([]string, error) {
	for {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return nil, err
		}
		var files []string
		for _, e := range entries {
			if e.Type().IsRegular() && isLicence(e.Name()) {
				files = append(files, filepath.Join(dir, e.Name()))
			}
		}
		if len(files) > 0 {
			sort.Strings(files)
			return files, nil
		}
		parent := filepath.Dir(dir)
		if !local || parent == dir {
			return nil, errors.New("no licence file")
		}
		dir = parent
	}
}

func isLicence(name string) bool {
	upper := strings.ToUpper(name)
	for _, prefix := range []string{"LICENSE", "LICENCE", "COPYING", "COPYRIGHT", "NOTICE", "PATENTS"} {
		if strings.HasPrefix(upper, prefix) {
			return true
		}
	}
	return false
}

func writeAtomic(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	temp := path + ".tmp"
	if err := os.WriteFile(temp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(temp, path)
}
