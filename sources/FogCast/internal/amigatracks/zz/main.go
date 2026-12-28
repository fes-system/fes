package main

import (
	"archive/zip"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"strings"

	at "github.com/fes-system/fes/sources/software/internal/amigatracks"
)

func main() {
	args := os.Args[1:]
	verbose := args[0] == "-v"
	if verbose {
		args = args[1:]
	}
	for _, p := range args {
		z, err := zip.OpenReader(p)
		if err != nil {
			fmt.Println("ZIP", p, err)
			continue
		}
		for _, f := range z.File {
			if !strings.HasSuffix(strings.ToLower(f.Name), ".ipf") {
				continue
			}
			r, err := f.Open()
			if err != nil {
				continue
			}
			d, err := io.ReadAll(r)
			if err != nil {
				fmt.Println("READ", p, f.Name, err)
				continue
			}
			img, err := at.FromIPF(d)
			good := 0
			if err == nil {
				good = dos(img)
			}
			fmt.Printf("%v\t%s\tdos=%d %s\n", err, f.Name, good, survey(d))
			if verbose {
				dump(d)
			}
		}
		z.Close()
	}
}

func be(b []byte, n int) uint32 { return binary.BigEndian.Uint32(b[4*n:]) }

func recs(d []byte, fn func(k string, b, x []byte)) {
	for a := 0; a+12 <= len(d); {
		n := int(be(d[a:], 1))
		if n < 12 || a+n > len(d) {
			return
		}
		b, k := d[a+12:a+n], string(d[a:a+4])
		a += n
		var x []byte
		if k == "DATA" {
			l := int(be(b, 0))
			if a+l > len(d) {
				return
			}
			x = d[a : a+l]
			a += l
		}
		fn(k, b, x)
	}
}

func survey(d []byte) string {
	dens, flags, el, blocks := map[uint32]int{}, map[uint32]int{}, map[int]int{}, map[uint32]uint32{}
	var enc, plat, hi uint32
	lo, fuzzy := uint32(1<<30), 0
	recs(d, func(k string, b, x []byte) {
		switch k {
		case "INFO":
			enc, plat = be(b, 1), be(b, 12)
		case "IMGE":
			blocks[be(b, 13)] = be(b, 10)
			dens[be(b, 2)]++
			if be(b, 2) > 1 {
				lo, hi = min(lo, be(b, 9)), max(hi, be(b, 9))
			}
			fuzzy += int(be(b, 12) & 1)
		case "DATA":
			for i := 0; i < int(blocks[be(b, 3)]) && len(x) >= 32*i+32; i++ {
				g := x[32*i:]
				fl := be(g, 5)
				flags[fl]++
				for o := int(be(g, 7)); o < len(x) && x[o] != 0; {
					w, t, s := int(x[o]>>5), int(x[o]&31), 0
					for j := 1; j <= w; j++ {
						s = s<<8 | int(x[o+j])
					}
					if enc == 2 && fl&4 != 0 {
						s = (s + 7) / 8
					}
					el[t]++
					o += 1 + w
					if t != 5 {
						o += s
					}
				}
			}
		}
	})
	return fmt.Sprintf("enc=%d plat=%d dens=%v cells=%d..%d fuzzy=%d flags=%v el=%v", enc, plat, dens, lo, hi, fuzzy, flags, el)
}

func dump(d []byte) {
	n := map[uint32]int{}
	recs(d, func(k string, b, x []byte) {
		if k == "IMGE" {
			fmt.Printf(" IMGE %d.%d dens=%d start=%d data=%d gap=%d track=%d blocks=%d flags=%d key=%d\n", be(b, 0), be(b, 1), be(b, 2), be(b, 6), be(b, 7), be(b, 8), be(b, 9), be(b, 10), be(b, 12), be(b, 13))
			n[be(b, 13)] = int(be(b, 10))
		}
		if k == "DATA" {
			for i := 0; i < n[be(b, 3)]; i++ {
				g := x[32*i:]
				o := int(be(g, 7))
				fmt.Printf("  blk %d data=%d gap=%d go=%d ct=%d enc=%d fl=%d def=%02x do=%d : %x\n", i, be(g, 0), be(g, 1), be(g, 2), be(g, 3), be(g, 4), be(g, 5), be(g, 6), o, x[o:min(o+20, len(x))])
				if go_ := int(be(g, 2)); be(g, 5)&3 != 0 && go_ < len(x) {
					fmt.Printf("      gap@extra %x\n", x[go_:min(go_+20, len(x))])
				}
			}
		}
	})
}

// dos counts the good AmigaDOS sectors, read cell by cell like a drive would.
func dos(img []byte) int {
	good := 0
	for t := range at.Tracks {
		slot := img[t*16384 : (t+1)*16384]
		beats, last := int(binary.BigEndian.Uint16(slot[4:])), int(binary.BigEndian.Uint16(slot[6:]))
		n := (beats-1)*112 + last
		cell := func(i int) uint32 {
			i %= n
			return uint32(slot[16+i/112*16+i%112/8]>>(7-i%112%8)) & 1
		}
		var sh uint32
		seen := map[uint32]bool{}
		for i := 0; i < n+32; i++ {
			sh = sh<<1 | cell(i)
			if sh != 0x44894489 {
				continue
			}
			long := func(k int) uint32 {
				var v uint32
				for j := range 32 {
					v = v<<1 | cell(i+1+32*k+j)
				}
				return v & 0x55555555
			}
			info := long(0)<<1 | long(1)
			var hs, ds uint32
			for k := range 10 {
				hs ^= long(k)
			}
			for k := range 256 {
				ds ^= long(14 + k)
			}
			if hs == long(10)<<1|long(11) && ds == long(12)<<1|long(13) && info>>24 == 0xff && int(info>>16&255) == t {
				seen[info>>8&255] = true
			}
		}
		good += len(seen)
	}
	return good
}
