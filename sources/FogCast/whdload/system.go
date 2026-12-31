package whdload

import (
	"bytes"
	"errors"
	"io"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// System is what a person's own files give the image besides the game:
// WHDLoad, and the relocation tables that go with Kickstarts.
type System struct {
	// Loader is the newest WHDLoad program found, or nil.
	Loader  []byte
	version [2]int
	// Tables are the relocation tables by the name of their Kickstart, in
	// capitals: "34005.A500".
	Tables map[string][]byte
}

var (
	loaderVersion = regexp.MustCompile(`\$VER: WHDLoad (\d{1,4})\.(\d{1,4})`)
	tableName     = regexp.MustCompile(`(?i)^kick(\d{5}\.A\d{3,4})\.RTB$`)
	kickstartName = regexp.MustCompile(`(?i)(\d{5}\.A\d{3,4})\x00`)
)

// tableMax is far above the few KiB of a relocation table.
const tableMax = 1 << 20

// Add takes what it can use from a file: the program itself, a table, or an
// archive with either, such as WHDLoad's own distribution.
func (s *System) Add(name string, source io.ReaderAt, size int64) error {
	files, err := archiveFiles(source, size, false)
	if errors.Is(err, ErrNotPackage) {
		files = []diskFile{{path: path.Base(name), size: size, read: func() ([]byte, error) {
			data := make([]byte, size)
			_, err := io.ReadFull(io.NewSectionReader(source, 0, size), data)
			return data, err
		}}}
	} else if err != nil {
		return err
	}
	for _, file := range files {
		base := path.Base(file.path)
		table := tableName.FindStringSubmatch(base)
		if file.size > tableMax || (table == nil && !strings.EqualFold(base, "WHDLoad")) {
			continue
		}
		data, err := file.read()
		if err != nil {
			return err
		}
		if table != nil {
			if s.Tables == nil {
				s.Tables = map[string][]byte{}
			}
			s.Tables[strings.ToUpper(table[1])] = data
			continue
		}
		// An Amiga program starts with a hunk header.
		found := loaderVersion.FindSubmatch(data)
		if found == nil || !bytes.HasPrefix(data, []byte{0, 0, 3, 0xf3}) {
			continue
		}
		major, _ := strconv.Atoi(string(found[1]))
		minor, _ := strconv.Atoi(string(found[2]))
		if version := [2]int{major, minor}; s.Loader == nil || slices.Compare(version[:], s.version[:]) > 0 {
			s.Loader, s.version = data, version
		}
	}
	return nil
}

// Kickstarts names the Kickstarts that the game's slave can run on, such as
// "34005.A500". It needs one of them, or none if there are no names.
func (g *Game) Kickstarts() ([]string, error) {
	var names []string
	for _, file := range g.files {
		if file.path != "Game/"+g.slave {
			continue
		}
		data, err := file.read()
		if err != nil {
			return nil, err
		}
		for _, match := range kickstartName.FindAllSubmatch(data, -1) {
			if name := strings.ToUpper(string(match[1])); !slices.Contains(names, name) {
				names = append(names, name)
			}
		}
	}
	return names, nil
}
