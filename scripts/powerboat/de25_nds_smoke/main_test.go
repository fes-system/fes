// SPDX-License-Identifier: GPL-3.0-or-later
package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/fes-system/fes/sources/software/host"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/remoteinput"
	"github.com/fes-system/fes/sources/software/targetclient"
)

// Keep the mock frames small in source. Distinct states still require an
// exact full-frame match, including pixels unrelated to the score.
func picture(score int) []byte {
	return bytes.Repeat([]byte{77, byte(score), 12}, 512*192)
}

// diagnostic/wdepth.md puts the crossing between columns 84 and 85 in
// both draw orders. Each raw row pairs the upper LCD with the status LCD.
func wdepthPicture(fault string) []byte {
	red, green := []byte{255, 0, 0}, []byte{0, 255, 0}
	band := func(first, second []byte) []byte {
		half := append(bytes.Repeat(first, 85), bytes.Repeat(second, 43)...)
		upper, lower := bytes.Repeat(half, 2), bytes.Repeat(green, 256)
		switch fault {
		case "wdepth-panels-wrong":
			upper, lower = lower, upper
		case "wdepth-status-wrong":
			lower = bytes.Repeat(red, 256)
		}
		return bytes.Repeat(append(upper, lower...), 64)
	}
	z, w := band(red, green), band(green, red)
	if fault == "wdepth-z-wrong" {
		w = z
	}
	return append(append(z, w...), z...)
}

// Parquet's live quad strips occupy the left LCD. The captured triangles
// on the right split each 8x6 tile along alternating diagonals. Count
// pixel centers on the bright side in each of the tile's six rows.
func parquetPicture() []byte {
	bright := [...]int{7, 6, 5, 3, 2, 1}
	data := make([]byte, 0, 512*192*3)
	for y := 0; y < 192; y++ {
		row := y / 6
		g := byte(31 - row)
		g = g<<1 | g>>4 // RGB555 to FV56
		for x := 0; x < 512; x++ {
			col := x % 256 / 8
			r, b := byte(col/2), byte(2+col%2)
			light := (col+row)%2 == 1
			if x >= 256 {
				b += 16
				u := x % 8
				if light {
					u = 7 - u
				}
				light = u < bright[y%6]
			}
			if light {
				r += 16
				b += 12
			}
			data = append(data, r<<3|r>>2, g<<2|g>>4, b<<3|b>>2)
		}
	}
	return data
}

var launches = [...]struct{ name, card string }{
	{"beacon", "touch"}, {"save-write", "save"}, {"kites", "kites"}, {"companion-write", "companion"},
	{"save-reload", "save"}, {"flash-write", "flash"}, {"companion-reload", "companion"},
	{"ribbons", "ribbons"}, {"flash-reload", "flash"}, {"loopback", "loopback"}, {"capacity", "capacity"},
	{"regatta", "regatta"}, {"clock", "clock"}, {"wdepth", "wdepth"}, {"buttons", "buttons"},
	{"parquet", "parquet"},
}

func mockCard(name string) []byte {
	if name == "save" || name == "companion" {
		card := make([]byte, 0x4200)
		copy(card[0x4020:], []byte{0x53, 0x70, 0xa0, 0xe3})
		if name == "companion" {
			card[0x4020] = 0xa6
		}
		return card
	}
	return bytes.Repeat([]byte(name), 128)
}

func mockCards(t *testing.T) map[string][]byte {
	original := cardSHA
	t.Cleanup(func() { cardSHA = original })
	cardSHA = map[string]string{}
	cards := map[string][]byte{}
	for _, step := range launches {
		if len(original[step.card]) != 64 {
			t.Fatal("missing card pin", step.card)
		}
		cards[step.card] = mockCard(step.card)
		cardSHA[step.card] = digestOf(cards[step.card])
	}
	return cards
}

func TestReadCards(t *testing.T) {
	cards := mockCards(t)
	delete(cards, "companion") // Derived in memory.
	dir := t.TempDir()
	write := func(name string, data []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name+".nds"), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	for name, data := range cards {
		write(name, data)
	}
	if _, err := readCards(""); err == nil || !strings.Contains(err.Error(), "C_NDS_DIR") {
		t.Fatal("accepted missing fixture directory", err)
	}
	got, err := readCards(dir)
	if err != nil || len(got) != len(cardSHA) || !bytes.Equal(got["companion"], mockCard("companion")) {
		t.Fatal("expected twelve cards and the derived companion", err)
	}
	for name, data := range cards {
		if !bytes.Equal(got[name], data) {
			t.Fatal(name)
		}
		if err = os.Remove(filepath.Join(dir, name+".nds")); err != nil {
			t.Fatal(err)
		}
		for _, bad := range [][]byte{nil, {1}, bytes.Repeat([]byte{0}, len(data))} {
			if bad != nil {
				write(name, bad)
			}
			if _, err = readCards(dir); err == nil || !strings.Contains(err.Error(), name+".nds") {
				t.Fatalf("accepted missing or changed %s.nds: %v", name, err)
			}
		}
		write(name, data)
	}
	for _, bad := range [][]byte{make([]byte, 512), make([]byte, 0x4200)} {
		write("save", bad)
		cardSHA["save"] = digestOf(bad)
		if _, err := readCards(dir); err == nil || !strings.Contains(err.Error(), "initializer") {
			t.Fatal("accepted incorrect EEPROM seed instruction", err)
		}
	}
	write("save", cards["save"])
	cardSHA["save"] = digestOf(cards["save"])
	cardSHA["companion"] = cardSHA["save"]
	if _, err := readCards(dir); err == nil || !strings.Contains(err.Error(), "companion") {
		t.Fatal("accepted incorrect companion pin", err)
	}
}

func TestUnclaimed(t *testing.T) {
	for _, key := range []string{"DE25_POOL_HELD", "DE25_SERIAL", "DE25_CLAIM_TOKEN", "SERIAL", "KIT"} {
		t.Run(key, func(t *testing.T) {
			for _, name := range []string{"DE25_POOL_HELD", "DE25_SERIAL", "DE25_CLAIM_TOKEN", "SERIAL", "KIT"} {
				t.Setenv(name, "1")
			}
			t.Setenv(key, "")
			if err := run(inputs{}, nil); err == nil || !strings.Contains(err.Error(), "pool claim") {
				t.Fatal(err)
			}
		})
	}
}

// Exercise the real targetclient and KitLease over an in-memory RoundTripper.
// Model save publication at Stop. A subsequent launch only sees that key.
type guest struct {
	keys                             [2]uint16
	pen                              bool
	reports                          int
	revoking                         bool
	t                                *testing.T
	active                           protocol.Status
	fault                            string
	sequence                         uint32
	running, held, attached, claimed bool
	score, loads, stages             int
	saveGame, backup                 string
	saved                            map[string]bool
	events                           []string
}

func (g *guest) buttons() bool {
	return g.loads > 0 && launches[g.loads-1].name == "buttons"
}

func (g *guest) AttachInput(_ context.Context, a host.RemoteInputAttachment) error {
	want := host.RemoteInputAttachment{Core: protocol.NDSCore, Ports: true, NDSTouch: *g.active.RuntimeInput}
	if a.Core != want.Core || !a.Ports || a.NDSTouch != want.NDSTouch || !g.running || !g.held || (g.loads != 1 && !g.buttons()) {
		g.t.Fatal("bad attachment")
	}
	g.attached = true
	return nil
}
func (g *guest) Status() host.RemoteInputStatus { return host.RemoteInputStatus{SessionID: "1234"} }
func (g *guest) ClaimSource(id string) (host.RemoteInputEventSource, error) {
	if !g.attached || id != "1234" || g.claimed {
		g.t.Fatal("invalid source")
	}
	g.claimed = true
	return g, nil
}
func (g *guest) Check() error { return nil }
func (g *guest) Close() error { g.claimed = false; return nil }
func (g *guest) Detach(_ context.Context, _ string) error {
	if g.claimed {
		g.t.Fatal("source still attached")
	}
	g.attached = false
	return nil
}
func (g *guest) SendEvent(_ context.Context, e remoteinput.Event, _ time.Time) error {
	// Model the guest independently from the host's mask table.
	if g.buttons() {
		if !g.claimed || e.Player > 1 {
			g.t.Fatal("unbound button")
		}
		if e.Device == remoteinput.DeviceNDSTouch {
			if !remoteinput.ValidNDSTouch(e) {
				g.t.Fatal(e)
			}
			g.pen = e.Code == 1
		} else {
			var bit uint16
			for i, code := range []remoteinput.Code{remoteinput.ButtonB, remoteinput.ButtonA, remoteinput.ButtonSelect, remoteinput.ButtonStart, remoteinput.ButtonDPadRight, remoteinput.ButtonDPadLeft, remoteinput.ButtonDPadUp, remoteinput.ButtonDPadDown, remoteinput.ButtonR, remoteinput.ButtonL, remoteinput.ButtonY, remoteinput.ButtonX} {
				if e.Code == code {
					bit = 1 << i
				}
			}
			if bit == 0 || e.Device != remoteinput.DeviceGamepad {
				g.t.Fatal(e)
			}
			if e.Action == remoteinput.ActionPress {
				g.keys[e.Player] |= bit
			} else if e.Action == remoteinput.ActionRelease {
				g.keys[e.Player] &^= bit
			} else {
				g.t.Fatal(e)
			}
		}
		g.reports++
		return nil
	}
	if !g.claimed || e.Player != 0 {
		g.t.Fatal("unbound event")
	}
	if e.Device == remoteinput.DeviceNDSTouch {
		if !remoteinput.ValidNDSTouch(e) {
			g.t.Fatal(e)
		}
		if e.Code == 1 {
			if g.score != 1 || e.Value != 600*65536+760 {
				g.t.Fatal("wrong pen target")
			}
			g.score = 2
			g.events = append(g.events, "down")
		} else {
			g.events = append(g.events, "up")
			if g.fault == "lift" {
				return io.ErrUnexpectedEOF
			}
		}
		return nil
	}
	if e.Device != remoteinput.DeviceGamepad {
		g.t.Fatal(e)
	}
	g.events = append(g.events, fmt.Sprintf("%d:%d", e.Code, e.Action))
	if e.Action == remoteinput.ActionPress {
		if e.Code == remoteinput.ButtonB {
			g.score = 1
		} else {
			g.score = 0
		}
	}
	return nil
}

// Clock the guest's channel 14 shift register at the DS timer rate
// and hold each sign until the next edge. phase locates the first
// 48 kHz pair within one tap period after the guest's first sample.
func beaconTestBurst(phase int64) [800]int16 {
	var pairs [800]int16
	state := uint16(0x7fff)
	for i := range pairs {
		const period = 2048 * 48000
		if phase >= period {
			phase -= period
			feedback := state & 1
			state >>= 1
			if feedback != 0 {
				state ^= 0x6000
			}
		}
		pairs[i] = 960
		if state&1 != 0 {
			pairs[i] = -1024
		}
		phase += 33513982
	}
	return pairs
}

// A PCM2 burst spans more than one batched payload. Split it across
// chunks to exercise continuity at the press and within the noise.
func (g *guest) audio(w *httptest.ResponseRecorder, r *http.Request) {
	if !g.claimed || !g.running || r.URL.Query().Get("format") != "fesa" {
		g.t.Fatal("audio outside Beacon input")
	}
	id := g.active.RuntimeInput
	// A ends on block 304. Pen opens on the same newest (silent)
	// block. Before B the tap advances while the stream is closed.
	offset := []uint32{0, 303, 700}[g.score]
	if g.fault == "audio-reused-hit" && g.score == 1 {
		offset = 0
	}
	if g.fault == "audio-stale-reset" && g.score == 2 {
		offset = 302
	}
	burst := beaconTestBurst(int64(g.score) * 16756990)
	// 545 native samples produce 800 pairs at phase zero and 799
	// when the first tap arrives half a period after the onset.
	duration := 800
	if g.score == 1 && g.fault != "audio-off-grid-stop" {
		duration = 799
	}
	m := protocol.AudioChunkMetadata{Source: "pcm2", SampleRate: 48000, Channels: 2, SampleFormat: "s16le", CoreID: protocol.NDSCore, PackageID: id.PackageID, Generation: id.Generation, Sequence: offset + 8}
	switch g.fault {
	case "audio-header":
		m.Sequence++
	case "audio-origin":
		m.Source = "other"
	case "audio-package":
		m.PackageID = strings.Repeat("b", 64)
	case "audio-generation":
		m.Generation++
	}
	protocol.SetAudioStreamHeaders(w.Header(), m)
	// Open each stream before sending A, pen or B, while the score is
	// respectively 0, 1 or 2. First five chunks form the silent lead-in.
	hit := g.score < 2
	if g.fault == "audio-no-pen" && g.score == 1 {
		hit = false
	}
	if g.fault == "audio-reset" && g.score == 2 {
		hit = true
	}
	for n := 0; n < 38; n++ {
		if g.fault == "audio-truncated" && n == 7 {
			return
		}
		h := protocol.RawAudioStreamHeader{SampleRate: 48000, Channels: 2, PayloadBytes: 4096, FirstSequence: offset + uint32(8*n+1), Sequence: offset + uint32(8*n+8), MonoNS: uint64(offset) + uint64(8*n+1)}
		if n == 5 {
			switch g.fault {
			case "audio-time":
				h.MonoNS = 1
			case "audio-repeat":
				h.Sequence -= 8
				h.FirstSequence -= 8
			case "audio-gap":
				h.Sequence += 1
				h.FirstSequence += 1
			case "audio-length":
				h.Sequence--
			case "audio-format":
				h.Channels = 1
			case "audio-rate":
				h.SampleRate = 44100
			}
		}
		header, err := protocol.EncodeRawAudioStreamHeader(h)
		if err != nil {
			g.t.Fatal(err)
		}
		w.Write(header[:])
		data := make([]byte, 4096)
		for i := 0; i < 1024; i++ {
			pos := n*1024 + i - 5900
			if g.fault == "audio-tail" {
				pos -= 31000
			}
			var level int16
			if hit && pos >= 0 && pos < duration && g.fault != "audio-muted" {
				level = burst[pos]
				switch g.fault {
				case "audio-dc":
					level = -1024
				case "audio-square":
					level = -1024
					if (pos*84/800)%2 == 1 {
						level = 960
					}
				case "audio-phase-jump":
					// Change the second edge from 83 to 82. This is possible
					// in isolation, but incompatible with a first edge at 42.
					if pos == 82 {
						level = -1024
					}
				case "audio-shifted-edge":
					// Move one edge without changing the level or total count.
					if pos == 41 || pos == 42 {
						level = -1024
					}
				}
				if g.fault == "audio-reversed" {
					level = -64 - level
				}
				if g.fault == "audio-short" && pos >= 700 {
					level = 0
				}
				if g.fault == "audio-gain" {
					level /= 2
				}
				if g.fault == "audio-hole" && pos == 512 {
					level = 0
				}
			}
			if g.fault == "audio-early" && pos == -3000 || g.fault == "audio-late" && pos == 31900 {
				level = 960
			}
			binary.LittleEndian.PutUint16(data[4*i:], uint16(level))
			if g.fault != "audio-left-only" {
				binary.LittleEndian.PutUint16(data[4*i+2:], uint16(level))
			}
		}
		w.Write(data)
	}
}

func (g *guest) RoundTrip(r *http.Request) (*http.Response, error) {
	w := httptest.NewRecorder()
	reply := func(v any) {
		if err := json.NewEncoder(w).Encode(v); err != nil {
			g.t.Fatal(err)
		}
	}
	if r.Method == "POST" && r.URL.Path != "/v1/kit/claim" && (!g.held || r.Header.Get(targetclient.KitLeaseHeader) != "owned") {
		g.t.Fatal("unleased mutation", r.URL.Path)
	}
	idle := protocol.Status{State: protocol.StateIdle}
	switch r.URL.Path {
	case "/v1/kit/lease":
		if g.revoking {
			g.revoking = false
			reply(map[string]string{"state": "revoking"})
		} else if g.fault == "foreign" {
			reply(map[string]string{"state": "held", "generation": "other"})
		} else {
			reply(map[string]string{"state": "free"})
		}
	case "/v1/kit/claim":
		if g.held || g.loads != 0 {
			g.t.Fatal("reacquired lease")
		}
		g.held = true
		fmt.Fprint(w, `{"token":"owned","status":{"state":"held","generation":"our","expires_in_ms":60000}}`)
	case "/v1/status":
		if g.running {
			s := g.active
			if g.fault == "restart" {
				id := *s.RuntimeInput
				id.RuntimeInstance = strings.Repeat("b", 32)
				s.RuntimeInput = &id
			}
			reply(s)
		} else {
			reply(idle)
		}
	case "/v1/library/disk-images":
		if g.stages != g.loads || g.running || g.loads >= len(launches) {
			g.t.Fatal("wrong number of stages or no intervening Stop")
		}
		body, err := io.ReadAll(r.Body)
		wanted := mockCard(launches[g.loads].card)
		digest := digestOf(wanted)
		if err != nil || !bytes.Equal(body, wanted) || r.Header.Get(protocol.ImageRoleHeader) != "nds" || r.Header.Get(protocol.DiskImageHeader) != digest {
			g.t.Fatal("wrong staged card", g.loads)
		}
		g.stages++
		reply(protocol.DiskImageStatus{Size: r.ContentLength, Staged: true, SHA256: digest})
	case "/v1/library/core/load":
		body, _ := io.ReadAll(r.Body)
		if string(body) != "package" || r.Header.Get("X-FogCast-Package-ID") != g.active.CorePackage.PackageID {
			g.t.Fatal("wrong package")
		}
		game, card := r.Header.Get(protocol.LibraryGameHeader), r.Header.Get(protocol.NDSCardHeader)
		if g.stages != g.loads+1 || !protocol.ValidMediaGameID(game) {
			g.t.Fatal("invalid binding or no stage")
		}
		step := launches[g.loads]
		digest := digestOf(mockCard(step.card))
		g.backup = ""
		if step.card == "save" || step.card == "companion" || step.card == "flash" {
			if step.name == "save-write" {
				g.saveGame = game
				g.saved = make(map[string]bool)
			}
			size := ":65536"
			if step.card == "flash" {
				size = ":262144"
			}
			if card != digest+size || !strings.HasPrefix(game, "hil-save-") || g.saveGame != game {
				g.t.Fatal("wrong backup binding", step.name)
			}
			g.backup = game + ":" + digest
			if g.fault == "companion-write-shared" {
				g.backup = game + size // Mutation shares one slot across both EEPROMs.
			}
		} else if card != digest+":512" || game != "hil-"+step.name+"-"+digest {
			g.t.Fatal("wrong diagnostic binding", step.name)
		}
		if g.loads > 0 {
			if g.fault != step.name+"-generation" {
				g.active.RuntimeInput.Generation++
				g.active.CorePackage.Generation++
			}
			if g.fault == step.name+"-restarted" {
				g.active.RuntimeInput.RuntimeInstance = strings.Repeat("b", 32)
			}
		}
		g.sequence = 0
		g.loads++
		g.running = true
		if g.fault == step.name+"-lost" {
			return nil, io.ErrUnexpectedEOF
		}
		reply(g.active)
	case "/v1/audio/stream":
		g.audio(w, r)
	case "/v1/display/frame":
		if (g.loads == 1 && !g.claimed) || !g.running || r.URL.Query().Get("source") != "raw" || r.URL.Query().Get("format") != "raw" {
			g.t.Fatal("wrong capture")
		}
		g.sequence++
		m := protocol.DisplayFrameMetadata{CoreID: "fes.nds", PackageID: g.active.CorePackage.PackageID, Generation: g.active.RuntimeInput.Generation, Source: "raw", CaptureFormat: "fv56", PixelFormat: "rgb24", Width: 512, Height: 192, Sequence: g.sequence}
		name := launches[g.loads-1].name
		if name == "regatta" {
			// The first successful capture need not be frame one.
			m.Sequence += 40
			if g.sequence > 1 {
				name = "regatta-wave"
				if g.fault == "regatta-wave-repeat" {
					m.Sequence = 41
				}
			}
		}
		if name == "parquet" {
			// A repeated picture only counts 30 frames after the first
			// match. First offer an identical picture one frame too soon.
			m.Sequence = 47
			if g.fault == "parquet-stop" {
				m.Sequence = math.MaxUint32 - 30
			}
			if g.fault == "parquet-repeat-overflow" {
				m.Sequence = math.MaxUint32 - 29
			}
			if g.sequence > 1 {
				name = "parquet-repeat"
				if g.sequence == 2 || g.fault == "parquet-repeat-short" {
					m.Sequence += 29
				} else {
					m.Sequence += 30
				}
			}
		}
		if g.fault == name+"-stale" {
			m.Generation--
		}
		if g.score == 1 && g.fault == "stale" {
			m.Generation++
		}
		if g.fault == "scaled" {
			m.Source = "display"
		}
		protocol.SetDisplayFrameHeaders(w.Header(), m)
		data := picture(g.score)
		if g.fault == "dirty" && g.sequence >= 4 {
			data[0]++
		}
		switch launches[g.loads-1].card {
		case "kites":
			data = picture(3)
		case "ribbons":
			data = picture(4)
		case "regatta":
			if g.sequence == 1 || g.fault == "regatta-wave-stuck" {
				data = picture(5)
			} else {
				data = picture(6)
			}
		case "capacity":
			line := append(bytes.Repeat([]byte{0, 255, 33}, 256), bytes.Repeat([]byte{33, 0, 255}, 256)...)
			data = bytes.Repeat(line, 192)
		case "clock":
			line := append(bytes.Repeat([]byte{0, 255, 255}, 256), bytes.Repeat([]byte{255, 0, 255}, 256)...)
			data = bytes.Repeat(line, 192)
		case "buttons":
			v := g.keys[0] | g.keys[1] | 0x4000
			if g.pen {
				v |= 1 << 12
			}
			if g.fault == "stuck-x" && g.reports >= 2 {
				v |= 1 << 10
			}
			if g.fault == "missing-y" && g.keys[1] != 0 {
				v &^= 1 << 11
			}
			// RGB555 on both panels, with green expanded through six bits.
			r := byte(v & 31)
			green := byte(v >> 5 & 31)
			b := byte(v >> 10)
			data = bytes.Repeat([]byte{r*8 + r/4, green*8 + green/16*4 + green/8, b*8 + b/4}, 512*192)
		case "wdepth":
			data = wdepthPicture(g.fault)
		case "parquet":
			data = parquetPicture()
			if g.fault == "parquet-tail-wrong" {
				data[3*(191*512+255)] ^= 1 // final pixel of the live quad panel
			}
		case "loopback":
			data = bytes.Repeat([]byte{0, 255, 0}, 512*192)
		case "save", "companion", "flash":
			if g.saved[g.backup] && g.fault == "companion-write-shared" {
				data = bytes.Repeat([]byte{255, 0, 0}, 512*192)
			} else if g.saved[g.backup] {
				data = bytes.Repeat([]byte{0, 0, 255}, 512*192)
			} else {
				data = bytes.Repeat([]byte{0, 255, 0}, 512*192)
			}
		}
		switch g.fault {
		case name + "-red":
			data = bytes.Repeat([]byte{255, 0, 0}, 512*192)
		case name + "-unsaved":
			data = bytes.Repeat([]byte{0, 255, 0}, 512*192)
		case name + "-collision":
			data = bytes.Repeat([]byte{0, 0, 255}, 512*192)
		case name + "-wrong":
			data[len(data)-1]++
		}
		w.Write(data)
	case "/v1/stop":
		if deadline, ok := r.Context().Deadline(); !ok || time.Until(deadline) < 149*time.Second {
			g.t.Fatal("DS Stop deadline truncates the backup readback budget", deadline)
		}
		if g.attached {
			g.t.Fatal("stopped with attached pad")
		}
		g.events = append(g.events, "stop")
		if g.fault == "stop" || g.fault == launches[g.loads-1].name+"-stop" {
			reply(g.active)
		} else {
			g.running = false
			if g.backup != "" {
				g.saved[g.backup] = true
			}
			reply(idle)
		}
	case "/v1/kit/release":
		g.events = append(g.events, "release")
		g.held = false
		g.revoking = g.fault == "ok"
		if g.fault == "lease" {
			return nil, io.ErrUnexpectedEOF
		}
		reply(map[string]string{"state": "free"})
	default:
		g.t.Fatal(r.URL.Path)
	}
	return w.Result(), nil
}

func TestRun(t *testing.T) {
	cards := mockCards(t)
	saved, kites, ribbons, regatta := beaconRGB, kitesRGB, ribbonsRGB, regattaRGB
	t.Cleanup(func() { beaconRGB, kitesRGB, ribbonsRGB, regattaRGB = saved, kites, ribbons, regatta })
	kitesRGB, ribbonsRGB = digestOf(picture(3)), digestOf(picture(4))
	regattaRGB = [2]string{digestOf(picture(5)), digestOf(picture(6))}
	for i := range beaconRGB {
		beaconRGB[i] = digestOf(picture(i))
	}
	for _, fault := range []string{"ok", "stuck-x", "missing-y", "buttons-stale", "buttons-stop", "foreign", "beacon-lost", "scaled", "stale", "restart", "dirty", "lift", "stop", "lease",
		"audio-reused-hit", "audio-stale-reset", "audio-square", "audio-shifted-edge",
		"audio-phase-jump", "audio-off-grid-stop",
		"audio-header", "audio-tail", "audio-short", "audio-format", "audio-reversed", "audio-origin", "audio-package", "audio-generation", "audio-time", "audio-repeat", "audio-gap", "audio-rate",
		"audio-length", "audio-early", "audio-muted", "audio-left-only", "audio-reset", "audio-no-pen", "audio-dc", "audio-gain", "audio-hole", "audio-truncated", "audio-late",
		"save-write-red", "save-reload-unsaved", "save-reload-generation", "save-reload-restarted",
		"companion-write-shared", "companion-reload-unsaved", "companion-reload-stale",
		"flash-write-red", "flash-write-collision", "flash-write-stop", "flash-reload-lost", "flash-reload-unsaved",
		"flash-reload-stale", "flash-reload-generation", "flash-reload-restarted",
		"kites-generation", "kites-wrong", "ribbons-stale", "ribbons-wrong", "loopback-stale", "loopback-wrong",
		"capacity-stale", "capacity-red", "capacity-wrong", "regatta-stale", "regatta-wrong",
		"regatta-wave-stale", "regatta-wave-wrong", "regatta-wave-repeat", "regatta-wave-stuck", "regatta-stop",
		"clock-generation", "clock-stale", "clock-red", "clock-wrong", "clock-stop",
		"wdepth-generation", "wdepth-stale", "wdepth-panels-wrong", "wdepth-status-wrong",
		"wdepth-z-wrong", "wdepth-wrong", "wdepth-stop",
		"parquet-generation", "parquet-stale", "parquet-tail-wrong", "parquet-stop",
		"parquet-repeat-stale", "parquet-repeat-wrong", "parquet-repeat-short", "parquet-repeat-overflow"} {
		// In-memory receipts consume no tap blocks. Keep them independent
		// of host scheduling and run the observation timeouts in virtual time.
		run := func(t *testing.T) {
			var in inputs
			in.PackageID = strings.Repeat("c", 64)
			in.Descriptor.Build.ID = strings.Repeat("a", 32)
			in.archive = []byte("package")
			in.cards = cards
			p := &protocol.CorePackageStatus{CoreID: protocol.NDSCore, ProgrammingProfile: protocol.NDSProfile, Gamepad: true, PackageID: in.PackageID, Generation: 7, ABI: protocol.RuntimeContract{ID: "fes.computer", Major: 1}, BuildID: in.Descriptor.Build.ID, PersistenceMode: "persistent"}
			for _, id := range []string{"fes.fabric.de25-hps-window", protocol.NDSLoaderInterface, "fes.gamepad.ports", "fes.memory.hps-ddr"} {
				p.ActiveInterfaces = append(p.ActiveInterfaces, protocol.RuntimeInterface{ID: id, Major: 1})
			}
			g := &guest{t: t, fault: fault, active: protocol.Status{State: protocol.StateActive, Development: true, CorePackage: p, RuntimeInput: &protocol.RuntimeInputIdentity{Kind: protocol.RuntimeInputDescribed, RuntimeInstance: strings.Repeat("a", 32), PackageID: in.PackageID, Generation: 7}}}
			base := &url.URL{Scheme: "http", Host: "fixture.invalid"}
			client := &http.Client{Transport: g}
			lease := targetclient.NewKitLease(base, "fixture", client, "nds", "test")
			s := smoke{targetclient.NewClient(base, "fixture", client).WithKitLease(lease), g, in, t.TempDir(), map[string]any{}}
			ctx := t.Context()
			if fault == "stuck-x" || fault == "missing-y" || fault == "dirty" || fault == "companion-write-shared" || strings.HasSuffix(fault, "-red") || strings.HasSuffix(fault, "-unsaved") ||
				strings.HasSuffix(fault, "-collision") || strings.HasSuffix(fault, "-wrong") ||
				fault == "regatta-wave-repeat" || fault == "regatta-wave-stuck" || fault == "parquet-repeat-short" {
				deadline, cancel := context.WithTimeout(ctx, 750*time.Millisecond)
				defer cancel()
				ctx = deadline
			}
			err := s.play(ctx)
			if (err == nil) != (fault == "ok") || g.held || g.attached {
				t.Fatalf("err=%v, events=%v", err, g.events)
			}
			events := strings.Join(g.events, " ")
			if fault == "foreign" {
				if events != "" {
					t.Fatal(events)
				}
				return
			}
			if !strings.HasSuffix(events, "stop release") {
				t.Fatal(events)
			}
			if fault == "stuck-x" || fault == "missing-y" {
				failed, count := "release-x", 2
				if fault == "missing-y" {
					failed, count = "chord-ly", 27
				}
				if g.reports != count || s.report[failed] != nil || !strings.Contains(err.Error(), failed) ||
					s.report["buttons_idle"] != true || s.report["lease_free"] != true || s.report["stopped_idle"] != nil {
					t.Fatal("wrong button failure or cleanup", fault, g.reports, err)
				}
			}
			if strings.HasPrefix(fault, "audio-") {
				if g.loads != 1 || s.report["beacon_idle"] != true || s.report["lease_free"] != true || s.report["stopped_idle"] != nil || !strings.Contains(err.Error(), "audio") {
					t.Fatal("wrong audio failure or cleanup", fault, err, events)
				}
			}
			if fault == "stale" && events != "105:1 105:0 stop release" {
				t.Fatal(events)
			}
			for index, step := range launches {
				if !strings.HasPrefix(fault, step.name+"-") {
					continue
				}
				// Stop can fail after a good frame. Never boot another guest.
				if g.loads != index+1 || s.report["stopped_idle"] != nil {
					t.Fatal("continued after failed guest", step.name, g.loads)
				}
				captured := s.report[step.name] != nil
				idle := s.report[step.name+"_idle"] == true
				if step.name == "regatta" || step.name == "parquet" {
					// Keep only verified pictures. A failed Stop follows both.
					next := "regatta-wave"
					if step.name == "parquet" {
						next = "parquet-repeat"
					}
					stopFailed := fault == step.name+"-stop"
					wantFirst := stopFailed || strings.HasPrefix(fault, next+"-")
					if fault == "parquet-repeat-overflow" {
						if g.sequence != 1 || !strings.Contains(err.Error(), "sequence") {
							t.Fatal("expected overflow rejection before a second capture", g.sequence, err)
						}
					} else if (g.sequence == 0) != (fault == step.name+"-generation") || (wantFirst && g.sequence < 2) {
						t.Fatal("did not reach the intended frame", fault, g.sequence)
					}
					if idle == stopFailed || s.report["lease_free"] != true {
						t.Fatal("incorrect cleanup after", fault)
					}
					for name, want := range map[string]bool{step.name: wantFirst, next: stopFailed} {
						_, statErr := os.Stat(filepath.Join(s.out, name+".ppm"))
						if (s.report[name] != nil) != want || (want && statErr != nil) || (!want && !os.IsNotExist(statErr)) {
							t.Fatal("incorrect frame evidence after", fault, name, statErr)
						}
					}
					continue
				}
				if step.name == "clock" || step.name == "wdepth" {
					_, statErr := os.Stat(filepath.Join(s.out, step.name+".ppm"))
					if s.report["lease_free"] != true || (g.sequence == 0) != (fault == step.name+"-generation") ||
						(captured && statErr != nil) || (!captured && !os.IsNotExist(statErr)) {
						t.Fatal("incorrect frame evidence or cleanup after", fault, g.sequence, statErr)
					}
				}
				if fault == step.name+"-stop" {
					if !captured || idle {
						t.Fatal("failed Stop marked idle", step.name)
					}
				} else if captured || !idle {
					t.Fatal("failed guest accepted or cleanup skipped", step.name)
				}
			}
			if fault == "companion-write-shared" && (g.sequence == 0 || !g.saved[g.backup]) {
				t.Fatal("companion never observed the first card's save")
			}
			if fault == "ok" {
				for i, action := range []string{"a-score", "pen-score", "b-reset"} {
					offset := []uint32{0, 303, 700}[i]
					metric, ok := s.report[action+"_audio"].(beaconAudio)
					want := []int{800, 799, 0}[i]
					if !ok || metric.FirstBlock != offset+1 || metric.LastBlock != offset+304 || metric.Quiet != 5120 || metric.InFlight != 0 || metric.Observed != 33792 || metric.Samples != want {
						t.Fatal("missing audio check", action)
					}
				}
				files, err := os.ReadDir(s.out)
				if err != nil || g.reports != 30 || g.pen || g.keys != [2]uint16{} || len(files) != len(launches)+5+30 || g.loads != len(launches) || len(g.saved) != 3 || s.report["save_game_id"] != g.saveGame ||
					events != "105:1 105:0 down up 104:1 104:0"+strings.Repeat(" stop", len(launches))+" release" ||
					s.report["stopped_idle"] != true || s.report["lease_free"] != true {
					t.Fatal(events)
				}
				for index, step := range launches {
					id, ok := s.report[step.name+"_session"].(protocol.RuntimeInputIdentity)
					if !ok || id.Generation != uint64(7+index) || s.report[step.name+"_idle"] != true {
						t.Fatal("invalid session or idle state", step.name, id)
					}
					frames := []string{step.name}
					if index == 0 {
						frames = []string{"boot", "a-score", "pen-score", "b-reset"}
					} else if step.name == "regatta" {
						frames = []string{"regatta", "regatta-wave"}
					} else if step.name == "parquet" {
						frames = []string{"parquet", "parquet-repeat"}
					}
					var last uint32
					for phase, name := range frames {
						rec := s.report[name].(map[string]any)
						meta := rec["frame"].(protocol.DisplayFrameMetadata)
						if meta.Sequence <= last || (step.name == "regatta" && rec["rgb_sha256"] != regattaRGB[phase]) {
							t.Fatal("wrong frame order or phase", name, meta.Sequence, last)
						}
						if step.name == "parquet" && (meta.Sequence != uint32(47+30*phase) || rec["rgb_sha256"] != parquetRGB) {
							t.Fatal("wrong Parquet frame or sequence", name, meta.Sequence)
						}
						last = meta.Sequence
						data, err := os.ReadFile(filepath.Join(s.out, name+".ppm"))
						const header = "P6\n512 192\n255\n"
						if err != nil || !bytes.HasPrefix(data, []byte(header)) || len(data) != len(header)+512*192*3 ||
							rec["rgb_sha256"] != digestOf(data[len(header):]) || meta.PackageID != id.PackageID || meta.Generation != id.Generation || meta.Source != "raw" || meta.CaptureFormat != "fv56" {
							t.Fatal("invalid raw frame or evidence", name, err)
						}
					}
				}
				raw, err := os.ReadFile(filepath.Join(s.out, "a-score.ppm"))
				if err != nil || !bytes.Equal(raw, append([]byte("P6\n512 192\n255\n"), picture(1)...)) {
					t.Fatal("missing raw frame")
				}
			}
		}
		t.Run(fault, func(t *testing.T) { synctest.Test(t, run) })
	}
}

// The tap keeps recording while the input receipt is in flight. A reset
// must stay silent for the full check even when the target is slow.
func TestBeaconDelayedReceipt(t *testing.T) {
	for _, noisy := range []bool{true, false} {
		synctest.Test(t, func(t *testing.T) {
			const delay = 750 * time.Millisecond
			var data bytes.Buffer
			// 38 batches only cover the preroll and the first 704 ms.
			for n := 0; n < 74; n++ {
				h := protocol.RawAudioStreamHeader{SampleRate: 48000, Channels: 2, PayloadBytes: 4096, FirstSequence: uint32(n*8 + 1), Sequence: uint32(n*8 + 8), MonoNS: 1 + uint64(n)*1024*1000000000/48000}
				raw, err := protocol.EncodeRawAudioStreamHeader(h)
				if err != nil {
					t.Fatal(err)
				}
				data.Write(raw[:])
				var batch [4096]byte
				if noisy && n == 41 {
					batch[0], batch[2] = 1, 1
				}
				data.Write(batch[:])
			}
			var m beaconAudio
			var presses int
			err := m.measure(&data, "8", 0, false, func() error {
				presses++
				time.Sleep(delay)
				return nil
			})
			if presses != 1 || noisy != (err != nil) || noisy && !strings.Contains(err.Error(), "unexpected stereo pair") {
				t.Errorf("noisy=%v, presses=%d, result=%+v, error=%v", noisy, presses, m, err)
			}
			if !noisy && (m.InFlight != 36000 || m.Observed-m.InFlight < 33600) {
				t.Errorf("only %d pairs after input including 36000 waiting on receipt", m.Observed)
			}
		})
	}
}
