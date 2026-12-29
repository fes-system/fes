package whdload

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
)

// testIcon is a project icon of 8 by 2 pixels with a picture for each state.
func testIcon(toolTypes ...string) []byte {
	icon := make([]byte, 78)
	binary.BigEndian.PutUint16(icon, 0xe310)
	for _, at := range []int{22, 26, 50, 54} {
		icon[at+3] = 1
	}
	for range 2 {
		image := make([]byte, 20)
		image[5], image[7], image[9], image[13] = 8, 2, 2, 1
		icon = append(append(icon, image...), make([]byte, 2*2*2)...)
	}
	text := func(s string) {
		icon = binary.BigEndian.AppendUint32(icon, uint32(len(s)+1))
		icon = append(append(icon, s...), 0)
	}
	text("WHDLoad")
	icon = binary.BigEndian.AppendUint32(icon, uint32(4*(len(toolTypes)+1)))
	for _, line := range toolTypes {
		text(line)
	}
	return icon
}

func testZip(t *testing.T, files ...any) []byte {
	t.Helper()
	var out bytes.Buffer
	w := zip.NewWriter(&out)
	for i := 0; i < len(files); i += 2 {
		member, err := w.Create(files[i].(string))
		if err != nil {
			t.Fatal(err)
		}
		member.Write(files[i+1].([]byte))
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func openBytes(data []byte) (*Game, error) { return Open(bytes.NewReader(data), int64(len(data))) }

func TestImageStartsTheGame(t *testing.T) {
	data := testZip(t,
		"Turrican/", []byte{},
		"Turrican.info", testIcon("not this one"),
		"Turrican/ReadMe.info", testIcon("FONT=topaz"),
		"Turrican/Turrican.info", testIcon("*** note ***", "SLAVE=turrican.slave", "PRELOAD", "(NTSC)", "Custom1=1", "CONFIG=x", "SavePath=DH1:"),
		"Turrican/Turrican.Slave", []byte("slave"),
		"Turrican/data/disk.1", []byte("disk"),
	)
	game, err := openBytes(data)
	if err != nil {
		t.Fatal(err)
	}
	if game.Name != "Turrican" {
		t.Errorf("name = %q", game.Name)
	}
	image, err := game.Image([]SystemFile{{"C/WHDLoad", []byte("loader")}, {"Devs/Kickstarts/kick34005.A500", []byte("rom")}})
	if err != nil {
		t.Fatal(err)
	}
	out := make(memoryImage, image.Size())
	if err := image.Write(out); err != nil {
		t.Fatal(err)
	}
	files := readDisk(t, out).files
	if string(files["C/WHDLoad"]) != "loader" || string(files["Devs/Kickstarts/kick34005.A500"]) != "rom" ||
		string(files["Game/data/disk.1"]) != "disk" || string(files["Game/Turrican.Slave"]) != "slave" || files["Turrican.info"] != nil {
		t.Errorf("wrong files on the image: %d", len(files))
	}
	want := "FailAt 21\nStack 16384\nCD SYS:Game\nC:WHDLoad \"Turrican.Slave\" NOWRITECACHE SPLASHDELAY=0 PRELOAD CUSTOM1=\"1\"\n"
	if got := string(files["S/Startup-Sequence"]); got != want {
		t.Errorf("startup = %q", got)
	}
}

func TestOpenPackages(t *testing.T) {
	archive, err := os.ReadFile("testdata/lh5.lha")
	if err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string][]byte{
		"archive":           archive,
		"archive in a zip":  testZip(t, "Fixture_v1.0.lha", archive, "readme.txt", []byte("hello")),
		"files at the root": testZip(t, "Fixture.slave", []byte("x"), "data", []byte("y")),
	} {
		game, err := openBytes(data)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if game.Name != "Fixture" || len(game.options) != 0 {
			t.Errorf("%s: %s", name, game.startup())
		}
	}
	for name, data := range map[string][]byte{
		"a zipped disk": testZip(t, "game.adf", []byte("disk")),
		"no archive":    []byte(strings.Repeat("text", 20)),
		"nothing":       nil,
	} {
		if _, err := openBytes(data); !errors.Is(err, ErrNotPackage) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// With several slaves, the icon decides, and the first one by name when
// several icons do.
func TestSlaveChoice(t *testing.T) {
	game, err := openBytes(testZip(t,
		"G/A.Slave", []byte("a"), "G/B.Slave", []byte("b"), "G/C.Slave", []byte("c"),
		"G/two.info", testIcon("SLAVE=C.Slave", "NTSC"), "G/one.info", testIcon("SLAVE=B.Slave", "PAL")))
	if err != nil {
		t.Fatal(err)
	}
	if game.slave != "B.Slave" || !slices.Equal(game.options, []string{"PAL"}) {
		t.Errorf("starts %s %q", game.slave, game.options)
	}
}

func TestDamagedIcon(t *testing.T) {
	icon := testIcon("SLAVE=A.Slave", "PRELOAD")
	if got := iconToolTypes(icon); !slices.Equal(got, []string{"SLAVE=A.Slave", "PRELOAD"}) {
		t.Fatalf("tool types = %q", got)
	}
	for i := range icon {
		iconToolTypes(icon[:i])
		bad := bytes.Clone(icon)
		bad[i] ^= 0xff
		iconToolTypes(bad)
	}
}
