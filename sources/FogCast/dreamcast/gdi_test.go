package dreamcast

import (
	"errors"
	"strings"
	"testing"
)

func TestGDI(t *testing.T) {
	text := "3\r\n1 0 4 2048 \"two tracks.bin\" 0\r\n2 450 0 2352 sound.raw 0\r\n3 45000 4 2352 \"two tracks.bin\" 4096\r\n"
	size := func(s string) (int64, error) {
		switch s {
		case "two tracks.bin":
			return 4096 + 2*2352, nil
		case "sound.raw":
			return 2352, nil
		}
		return 0, errors.New("missing track")
	}
	tracks, err := ParseGDI([]byte(text), size)
	if err != nil || len(tracks) != 3 || tracks[0].End != 152 || tracks[1].Start != 600 || tracks[2] != (Track{45150, 45152, 4, 2352, "two tracks.bin", 4096}) {
		t.Fatalf("tracks %+v, %v", tracks, err)
	}
	for _, change := range [][2]string{{"3\r", "99\r"}, {"2 450", "2 0"}, {"0 2352", "0 2048"}, {"45000", "44999"}, {"4096", "4095"}, {"4096", "0"}, {"4096", "-1"}, {"two tracks", "../track"}, {"sound.raw", "missing"}, {"sound.raw", "/absolute"}, {"sound.raw", "sub\\track"}, {" 0\r\n3", " 0 extra\r\n3"}, {"1 0", "1 1"}} {
		bad := strings.Replace(text, change[0], change[1], 1)
		if _, err := ParseGDI([]byte(bad), size); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	for _, bad := range []string{"", text + "\x00", text + "garbage", text + strings.Repeat(" ", MaxGDIBytes)} {
		if _, err := ParseGDI([]byte(bad), size); err == nil {
			t.Errorf("accepted %d bytes", len(bad))
		}
	}
}
