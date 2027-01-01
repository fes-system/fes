package amigatracks

import (
	"archive/zip"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

func crcST(data []byte) uint16 {
	c := uint16(0xffff)
	for _, v := range data {
		c ^= uint16(v) << 8
		for range 8 {
			if c&0x8000 != 0 {
				c = c<<1 ^ 0x1021
			} else {
				c <<= 1
			}
		}
	}
	return c
}

// describe: list of sectors "id/size/crcflags", plus whether noise in data, deleted marks
func describeST(t track, cyl, side uint32) (string, map[int][]byte) {
	n := len(t.cells)
	at := func(i int) byte { return t.cells[i%n] }
	noisy := false
	rd := func(p, k int) []byte { // k bytes from cell p
		out := make([]byte, k)
		for i := range out {
			for b := 0; b < 8; b++ {
				q := (p + i*16 + b*2 + 1) % n
				if t.noise[q] { noisy = true }
				out[i] = out[i]<<1 | at(q)
			}
		}
		return out
	}
	syncAt := func(p int) bool {
		var w uint64
		for i := 0; i < 48; i++ { w = w<<1 | uint64(at(p+i)) }
		return w == 0x448944894489
	}
	var marks []int
	for p := 0; p < n; p++ { if at(p) == 0 && at(p+1) == 1 && syncAt(p) { marks = append(marks, p) } }
	sect := map[int][]byte{}
	odd := []string{}
	good := 0
	var id []byte; idp := -1
	for i := 0; i < len(marks)*2 && i < len(marks)+1; i++ {
		p := marks[i%len(marks)] 
		if i == len(marks) { if idp < 0 { break } }
		noisy = false
		m := rd(p+48, 1)[0]
		switch {
		case m == 0xfe:
			if i >= len(marks) { continue }
			h := append([]byte{0xa1,0xa1,0xa1}, rd(p+48, 7)...)
			if crcST(h) != 0 { odd = append(odd, "idcrc"); id = nil; idp=-1; continue }
			id = h[4:8]; idp = p
			if uint32(id[0]) != cyl || uint32(id[1]) != side { odd = append(odd, "idpos") }
		case m == 0xfb || m == 0xf8:
			if id == nil { if i < len(marks) && i > 0 { odd = append(odd, "nodid") }; continue }
			size := 128 << (id[3] & 3)
			noisy = false
			d := append([]byte{0xa1,0xa1,0xa1}, rd(p+48, size+3)...)
			ok := crcST(d) == 0
			r := int(id[2])
			if noisy { odd = append(odd, "fuzzy") }
			if m == 0xf8 { odd = append(odd, "deleted") }
			if !ok { odd = append(odd, "datacrc") }
			if size != 512 { odd = append(odd, fmt.Sprintf("size%d", size)) }
			if _, dup := sect[r]; dup { odd = append(odd, "dup") }
			if ok && size == 512 { sect[r] = d[4:4+512]; good++ }
			id = nil
		}
	}
	if len(marks) == 0 { return "nosync", sect }
	seq := 0
	for seq < 30 && sect[seq+1] != nil { seq++ }
	s := fmt.Sprintf("S%d", seq)
	if len(sect) != seq { s += fmt.Sprintf("+%d", len(sect)-seq) }
	sort.Strings(odd)
	last := ""
	for _, o := range odd { if o != last { s += "," + o; last = o } }
	return s, sect
}

func TestSurvey(t *testing.T) {
	dir := os.Getenv("ST_DIR")
	if dir == "" { t.Skip() }
	zips, _ := filepath.Glob(filepath.Join(dir, "*.zip"))
	hist := map[string]int{}
	for _, z := range zips {
		r, err := zip.OpenReader(z)
		if err != nil { fmt.Println("ERR", z, err); continue }
		for _, f := range r.File {
			if !strings.EqualFold(filepath.Ext(f.Name), ".ipf") { continue }
			rc, _ := f.Open(); data, _ := io.ReadAll(rc); rc.Close()
			line, class := surveyOne(data)
			hist[class]++
			fmt.Printf("%s | %s | %s\n", class, filepath.Base(f.Name), line)
		}
		r.Close()
	}
	fmt.Println("==", hist)
}

func surveyOne(file []byte) (string, string) {
	var encoder uint32
	headers := map[uint32]ipfTrack{}
	kinds := map[string][]string{}
	plat := ""
	dens := map[uint32]int{}
	var s0 map[int][]byte
	type key struct{c,s uint32}
	got := map[key]string{}
	for at := 0; at+12 <= len(file); {
		kind, size := string(file[at:at+4]), int(binary.BigEndian.Uint32(file[at+4:]))
		if size < 12 || at+size > len(file) { return "short", "BAD" }
		body := file[at+12 : at+size]
		at += size
		field := func(n int) uint32 { return binary.BigEndian.Uint32(body[4*n:]) }
		switch kind {
		case "INFO":
			encoder = field(1)
			plat = fmt.Sprint(field(12), field(13))
		case "IMGE":
			headers[field(13)] = ipfTrack{cylinder: field(0), side: field(1), density: field(2), start: field(6), cells: field(9), blocks: field(10)}
		case "DATA":
			length := int(field(0)); h := headers[field(3)]
			extra := file[at : at+length]; at += length
			dens[h.density]++
			d := ""
			if h.density == densityNoise || h.blocks == 0 { d = "noise" } else {
				tr, err := h.render(encoder, extra)
				if err != nil { d = "ERR " + err.Error() } else {
					var s map[int][]byte
					d, s = describeST(tr, h.cylinder, h.side)
					if h.cylinder == 0 && h.side == 0 { s0 = s }
				}
			}
			got[key{h.cylinder, h.side}] = d
		}
	}
	for k, d := range got { kinds[d] = append(kinds[d], fmt.Sprintf("%d.%d", k.c, k.s)) }
	bpb := ""
	if b := s0[1]; b != nil { bpb = fmt.Sprintf("bpb tot=%d spt=%d h=%d", binary.LittleEndian.Uint16(b[19:]), binary.LittleEndian.Uint16(b[24:]), binary.LittleEndian.Uint16(b[26:])) }
	names := []string{}
	for k, v := range kinds { sort.Strings(v); if len(v) > 4 { names = append(names, fmt.Sprintf("%s x%d", k, len(v))) } else { names = append(names, fmt.Sprintf("%s @%s", k, strings.Join(v, " "))) } }
	sort.Strings(names)
	plain, oddn, nine, ten, elev := 0, 0, 0, 0, 0
	for k, d := range got {
		if k.c >= 80 { continue }
		switch d {
		case "S9": nine++; plain++
		case "S10": ten++; plain++
		case "S11": elev++; plain++
		case "noise":
		default: oddn++
		}
	}
	class := "PROTECTED"
	if oddn == 0 {
		class = "PLAIN"
		if elev > 0 { class = "PLAIN11" } else if nine > 0 && ten > 0 { class = "MIXED" }
	} else if oddn <= 4 { class = "FEWODD" }
	return fmt.Sprintf("plat %s dens %v %s; %s", plat, dens, bpb, strings.Join(names, "; ")), class
}
