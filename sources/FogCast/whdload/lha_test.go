package whdload

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"os"
	"slices"
	"testing"
)

// The archives in testdata were packed by jLHA from made-up files: text that
// repeats, 700 bytes of noise, an empty file and a stand-in for a slave.
const fixtureText = "d1b7110dd9ee8715794fbfc97e7492c869560bb4a68235099af676baf163e02e"

func TestUnpackLHA(t *testing.T) {
	for _, name := range []string{"lh5", "lh6", "lh7"} {
		t.Run(name, func(t *testing.T) {
			data, err := os.ReadFile("testdata/" + name + ".lha")
			if err != nil {
				t.Fatal(err)
			}
			members, err := lhaMembers(bytes.NewReader(data), int64(len(data)))
			if err != nil {
				t.Fatal(err)
			}
			var names []string
			for _, m := range members {
				names = append(names, m.name)
				out, err := m.unpack()
				if err != nil {
					t.Fatalf("%s: %v", m.name, err)
				}
				if m.name == "Fixture/data/Text" {
					if m.method != "-"+name+"-" {
						t.Errorf("text is packed with %s", m.method)
					}
					if sum := sha256.Sum256(out); hex.EncodeToString(sum[:]) != fixtureText {
						t.Error("the text differs")
					}
				}
			}
			slices.Sort(names)
			want := []string{"Fixture/Empty", "Fixture/Fixture.Slave", "Fixture/Noise", "Fixture/data/Text"}
			if !slices.Equal(names, want) {
				t.Errorf("files = %q", names)
			}
		})
	}
}

// storedMember packs a file without compression under a level 0 or 1 header.
func storedMember(level byte, dir, name string, data []byte) []byte {
	var extended []byte
	if level == 1 && dir != "" {
		extended = binary.LittleEndian.AppendUint16(nil, uint16(len(dir)+3))
		extended = append(append(extended, 2), dir...)
	}
	body := []byte("-lh0-")
	body = binary.LittleEndian.AppendUint32(body, uint32(len(data)+len(extended)))
	body = binary.LittleEndian.AppendUint32(body, uint32(len(data)))
	body = append(body, 0, 0, 0, 0, 0x20, level, byte(len(name)))
	body = binary.LittleEndian.AppendUint16(append(body, name...), crc16(data))
	if level == 1 {
		body = append(body, 'A')
		if extended == nil {
			body = append(body, 0, 0)
		} else {
			body = append(body, extended[:2]...)
		}
	}
	var sum byte
	for _, b := range body {
		sum += b
	}
	out := append([]byte{byte(len(body)), sum}, body...)
	if extended != nil {
		out = append(append(out, extended[2:]...), 0, 0)
	}
	return append(out, data...)
}

func TestLHAHeaderLevels(t *testing.T) {
	data := storedMember(0, "", "Game\\Old\x00a comment", []byte("zero"))
	data = append(data, storedMember(1, "Game\xffdata\xff", "New", []byte("one"))...)
	data = append(data, storedMember(1, "", "Top", []byte("two"))...)
	data = append(data, 0)
	members, err := lhaMembers(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, m := range members {
		out, err := m.unpack()
		if err != nil {
			t.Fatal(err)
		}
		got[m.name] = string(out)
	}
	if len(got) != 3 || got["Game/Old"] != "zero" || got["Game/data/New"] != "one" || got["Top"] != "two" {
		t.Errorf("files = %q", got)
	}
}

// A damaged archive is refused; none may crash or hang the reader.
func TestDamagedLHA(t *testing.T) {
	good, err := os.ReadFile("testdata/lh5.lha")
	if err != nil {
		t.Fatal(err)
	}
	read := func(data []byte) error {
		members, err := lhaMembers(bytes.NewReader(data), int64(len(data)))
		for _, m := range members {
			if _, e := m.unpack(); e != nil {
				err = e
			}
		}
		return err
	}
	if err := read(good); err != nil {
		t.Fatal(err)
	}
	if err := read(good[:len(good)/2]); !errors.Is(err, errArchive) {
		t.Errorf("a cut archive: %v", err)
	}
	for i := 0; i < len(good); i += 7 {
		bad := bytes.Clone(good)
		bad[i] ^= 0x55
		read(bad)
	}
}
