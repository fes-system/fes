// SPDX-License-Identifier: GPL-3.0-or-later
// Run only within hil-de25-core.sh. The target agent owns the session and
// input bridge. No second daemon client or physical memory mapping is needed.
package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/fogcast"
	"github.com/fes-system/fes/sources/software/host"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/remoteinput"
	"github.com/fes-system/fes/sources/software/targetclient"
)

// scripts/de25_nds_fixture.py authenticates the family's inputs. Check the
// resulting private cards again when opening the bytes that will be uploaded.
var cardSHA = map[string]string{
	"buttons":   "e596527531fb2cd7bdf84bacb4536ec2bd8c66b3783f7bea1998efffbb0b24f7",
	"touch":     "59d503177d3a5fe1a9c61940927fe9c6aa6dab5a0db288a9134fd4e2e45c6e1a",
	"save":      "22b20e0bd63556a4f2dbd2f7764e831154d14fda91abcb4f67951564c5c37bdb",
	"companion": "589c36ded10c8d8ae73f82fea6d38af18ab09f378204e8a1d62d470a893465ed",
	"flash":     "68d9a7af7395df7883005fe4cea416420c829c43c251f5d6ff7ef3ad98123835",
	"kites":     "2650f74f9343847f74de85520cd7a093307937177cc86eca20b451fe16ba6693",
	"parquet":   "49d9b8ad76e77dafed6c9844921730feb181cbd40b5018c762ee6372dabd28e9",
	"regatta":   "d1bebb6dbffc01ffc76c42222bfe3147658f4f20b072ef1e852d89e50dd01886",
	"ribbons":   "7257235797a1017fb98146ff1363f3e8bd2b7536a579858a75aa5f52bfde6b11",
	"capacity":  "aa75916c8af32856fd4117e3fc39667a31170dfec122a4fd5675b24171e91bad",
	"clock":     "5d7dcf6ec4c04abafaa50f0dd86b0eaa391563d91c4944f6742ddb8ea9eec42c",
	"loopback":  "00d8e96f41733b94ba7a9bb2063ce1820f365e48f1c866a25bcb8ef86ab15d45",
	"wdepth":    "26807d01753605f6e684ba95fdbbdb645896e63de6db3733e0f5a632c27022ce",
}

type inputs struct {
	archive []byte
	cards   map[string][]byte
	corepackage.Inspection
}

func readCards(dir string) (map[string][]byte, error) {
	if dir == "" {
		return nil, errors.New("C_NDS_DIR is required")
	}
	cards := make(map[string][]byte, len(cardSHA))
	for name, want := range cardSHA {
		if name == "companion" {
			continue // Derived from the verified EEPROM card below.
		}
		path := filepath.Join(dir, name+".nds")
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() || !protocol.AdmitNDSCardSize(info.Size()) {
			return nil, fmt.Errorf("missing or invalid DS diagnostic %s.nds", name)
		}
		data, err := os.ReadFile(path)
		if err != nil || digestOf(data) != want {
			return nil, fmt.Errorf("DS diagnostic changed: %s.nds", name)
		}
		cards[name] = data
	}
	// The pinned save9.S starts the page pattern with MOV r7,#0x53.
	// Change only its seed so each card rejects the other's record.
	// Check the instruction and both card digests before staging.
	const seed = 0x4020
	companion := bytes.Clone(cards["save"])
	if len(companion) < seed+4 || !bytes.Equal(companion[seed:seed+4], []byte{0x53, 0x70, 0xa0, 0xe3}) {
		return nil, errors.New("unexpected DS EEPROM pattern initializer")
	}
	companion[seed] = 0xa6
	if digestOf(companion) != cardSHA["companion"] {
		return nil, errors.New("derived DS companion card digest mismatch")
	}
	cards["companion"] = companion
	return cards, nil
}

func readInputs(pkg, digest, dir string) (inputs, error) {
	var in inputs
	archive, err := os.ReadFile(pkg)
	if err != nil {
		return in, err
	}
	if digestOf(archive) != digest {
		return in, errors.New("sealed archive changed")
	}
	checked, err := corepackage.RetainArchive(context.Background(), int64(len(archive)), bytes.NewReader(archive))
	if err != nil {
		return in, err
	}
	in.Inspection = checked.Inspection()
	d := in.Descriptor
	if !slices.Contains(d.Interfaces, corepackage.Interface{ID: "fes.gamepad.ports", Major: 1, Required: true}) ||
		filepath.Base(pkg) != in.PackageID+".fcore" || !protocol.DeclaresNDS(d) || d.Source == nil ||
		d.Source.Repository != "https://github.com/fes-system/fes-nds" || d.Build.Repository != d.Source.Repository {
		return in, errors.New("expected the exact DE25 DS family package")
	}
	if in.cards, err = readCards(dir); err != nil {
		return in, err
	}
	in.archive = archive
	return in, nil
}

func digestOf(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }

// Complete 512x192 RGB24 frames, upper LCD on the left. From the family's
// machine simulation (diagnostic/touch.md), with nds_display.sv's green
// expansion and the runtime's FV56 unpack. See docs/de25-kit-hil.md.
var beaconRGB = [3]string{
	"353abd79b506bfe861c9c34837778f1d245457775830a07dd7c6d4138d05524a", // score 0, target 0
	"aedc6e91c54747ad9b4da8c35dfaf06f37bb93e687c56fef14bd63f63f1f1caf", // score 1, target 5
	"359175cfe61fd32c7f057aaf12ca54c7276ad2b3570ff2c40999d5bcaf1f3880", // score 2, target 1
}

// The graphics guests have distinct full-frame references. Both
// Loopback panels must be green, as for a successful initial save.
var (
	// With A released, require both right-facing pennant phases in order.
	regattaRGB = [2]string{
		"260bade8c57dca5606d9281a9db4bbb49bc39a0cbea6bd170f5a62135d8f0471",
		"b5007f65e5b6a52a56c19fc37a61b46ad7c3f22e23962e4d99a5ff76ffd44ccd",
	}
	kitesRGB    = "fb4ec63dd9bb07038e93261338231d9e8a50eb1d3e7a96ae52d2c7dc56906521"
	capacityRGB = "1bfad1a75e97c49c4c2c9cf2154a2265ccd1c9fbe68b1287df698ae495d13a63" // 64 MiB, 13E0 and 7C04 in RGB555
	clockRGB    = "654ea7c9f64f76dad98f865f51aedf9c84c044d4e27c4d51ae1801d8e66b5634" // cyan above, magenta below
	wdepthRGB   = "e326a21ec608479d2e1384841b9d1eaa264ccc30d7611407b96960d160fa6b53" // Z/W/Z bands on the left, green on the right
	parquetRGB  = "1c33f45642864fe90ce55bc33fee1de5969adb662528acee55b5c0ec366d1a22" // live quads and captured triangles
	ribbonsRGB  = "207bd543226bbb16f0dedb6df85471c37f71286e888251af20acf78f4f7a8cd8"
)

func session(s protocol.Status, in inputs) bool {
	p, id := s.CorePackage, s.RuntimeInput
	ports, _ := protocol.ControllerPorts(p)
	return s.State == protocol.StateActive && s.Development && s.LastError == nil && s.Recovery == "" &&
		protocol.NDSActive(p) && p.PackageID == in.PackageID && p.BuildID == in.Descriptor.Build.ID &&
		p.PersistenceMode == "persistent" && ports && id != nil && id.Validate() == nil &&
		id.Kind == protocol.RuntimeInputDescribed && id.PackageID == p.PackageID && id.Generation == p.Generation
}

type pad interface {
	AttachInput(context.Context, host.RemoteInputAttachment) error
	Status() host.RemoteInputStatus
	ClaimSource(string) (host.RemoteInputEventSource, error)
	Detach(context.Context, string) error
}

type smoke struct {
	client *targetclient.Client
	pad    pad
	in     inputs
	out    string
	report map[string]any
}

func (s *smoke) observe(ctx context.Context, id protocol.RuntimeInputIdentity, name, expected string, last uint32) (protocol.CapturedFrame, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	var f protocol.CapturedFrame
	var err error
	for {
		f, err = s.client.CaptureFrame(ctx, protocol.DisplayFrameOptions{Source: "raw", Format: "raw"})
		if err == nil {
			m := f.Meta
			if m.CoreID != protocol.NDSCore || m.PackageID != id.PackageID || m.Generation != id.Generation ||
				m.Source != "raw" || m.CaptureFormat != "fv56" || m.PixelFormat != "rgb24" || m.Width != 512 || m.Height != 192 || len(f.Data) != 512*192*3 {
				return f, fmt.Errorf("%s: wrong capture identity or geometry: %+v", name, m)
			}
			if m.Sequence > last && digestOf(f.Data) == expected {
				break
			}
		}
		select {
		case <-ctx.Done():
			return f, fmt.Errorf("%s: missing raw picture %s (last sequence %d digest %s, capture error %v)", name, expected, f.Meta.Sequence, digestOf(f.Data), err)
		case <-time.After(150 * time.Millisecond):
		}
	}
	// Frame headers bind package and generation. Re-read the runtime instance
	// before each new input so even a daemon restart at the same generation fails.
	live, err := s.client.Status(ctx)
	if err != nil || !session(live, s.in) || *live.RuntimeInput != id {
		return f, fmt.Errorf("%s: lost DS generation: %v", name, err)
	}
	s.report[name] = map[string]any{"frame": f.Meta, "rgb_sha256": digestOf(f.Data)}
	return f, os.WriteFile(filepath.Join(s.out, name+".ppm"), append([]byte("P6\n512 192\n255\n"), f.Data...), 0600)
}

func idle(status protocol.Status) bool {
	return status.State == protocol.StateIdle && status.CorePackage == nil && status.RuntimeInput == nil && status.LastError == nil && status.Recovery == ""
}

// Release returns while cleanup is running. Wait for that transition only.
// A foreign grant or blocked cleanup must never be treated as free.
func waitFree(parent context.Context, c *targetclient.Client) error {
	ctx, cancel := context.WithTimeout(parent, 20*time.Second)
	defer cancel()
	for {
		status, e := c.KitLeaseStatus(ctx)
		if e != nil {
			return e
		}
		if status.State == "free" {
			return nil
		}
		if status.State != "revoking" {
			return fmt.Errorf("kit lease state %q", status.State)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(150 * time.Millisecond):
		}
	}
}

// No launch retry or inference from a later status. The DS runtime cannot
// identify the loaded card after losing the launch reply.
func (s *smoke) play(ctx context.Context) (err error) {
	c := s.client
	if err = waitFree(ctx, c); err != nil {
		return err
	}
	before, err := c.Status(ctx)
	if err != nil || !idle(before) {
		return fmt.Errorf("expected idle before DS launch: %v", err)
	}
	lease := c.KitLease()
	if err = lease.Acquire(ctx); err != nil {
		return err
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		err = errors.Join(err, lease.Close(cleanup))
		if e := waitFree(cleanup, c); e != nil {
			err = errors.Join(err, e)
			return
		}
		s.report["lease_free"] = true
	}()
	// All three save cards share one fresh game ID. A capacity-only key
	// would expose the first record on the second 64 KiB card. Interleave
	// guests so consecutive pictures always differ.
	var nonce [16]byte
	rand.Read(nonce[:])
	game := fmt.Sprintf("hil-save-%x", nonce)
	s.report["save_game_id"] = game
	var prev protocol.RuntimeInputIdentity
	green := digestOf(bytes.Repeat([]byte{0, 255, 0}, 512*192))
	blue := digestOf(bytes.Repeat([]byte{0, 0, 255}, 512*192))
	for _, step := range []struct{ name, card, rgb string }{
		{"beacon", "touch", ""},
		{"save-write", "save", green},
		{"kites", "kites", kitesRGB},
		{"companion-write", "companion", green},
		{"save-reload", "save", blue},
		{"flash-write", "flash", green},
		{"companion-reload", "companion", blue},
		{"ribbons", "ribbons", ribbonsRGB},
		{"flash-reload", "flash", blue},
		{"loopback", "loopback", green},
		{"capacity", "capacity", capacityRGB},
		{"regatta", "regatta", regattaRGB[0]},
		{"clock", "clock", clockRGB},
		{"wdepth", "wdepth", wdepthRGB},
		{"buttons", "buttons", ""},
		{"parquet", "parquet", parquetRGB},
	} {
		card := protocol.NDSCard{SHA256: cardSHA[step.card], SaveBytes: 512}
		gameID := "hil-" + step.name + "-" + card.SHA256
		switch step.card {
		case "save", "companion":
			gameID, card.SaveBytes = game, 65536
		case "flash":
			gameID, card.SaveBytes = game, 262144
		}
		binding := protocol.LibraryMachineBinding{GameID: gameID, NDSCard: &card}
		if err = s.boot(ctx, &prev, step.name, binding, s.in.cards[step.card], step.rgb); err != nil {
			return fmt.Errorf("%s: %w", step.name, err)
		}
	}
	s.report["stopped_idle"] = true
	return nil
}

// Always finish Stop and confirm idle before the next load, including after
// losing a launch reply. Never attempt the next guest on uncertain cleanup.
func (s *smoke) boot(ctx context.Context, prev *protocol.RuntimeInputIdentity, name string,
	binding protocol.LibraryMachineBinding, image []byte, expected string) (err error) {
	c, in := s.client, s.in
	digest := binding.NDSCard.SHA256
	staged, err := c.StageNDSCard(ctx, digest, int64(len(image)), bytes.NewReader(image))
	if err != nil || !staged.Staged || staged.SHA256 != digest || staged.Size != int64(len(image)) {
		return fmt.Errorf("DS staging failed: %v", err)
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 150*time.Second)
		defer cancel()
		stopped, e := c.StopWithMediaSave(cleanup)
		live, check := c.Status(cleanup)
		if e != nil || !idle(stopped) || check != nil || !idle(live) {
			err = errors.Join(err, fmt.Errorf("DS stop or idle check failed: %s (%v), %s (%v)", stopped.State, e, live.State, check))
			return
		}
		s.report[name+"_idle"] = true
	}()
	active, err := c.LoadLibraryMachineCore(ctx, int64(len(in.archive)), bytes.NewReader(in.archive), in.PackageID, binding)
	if err != nil || !session(active, in) {
		return fmt.Errorf("DS launch did not confirm the requested session: %v", err)
	}
	id := *active.RuntimeInput
	if prev.Generation != 0 && (prev.RuntimeInstance != id.RuntimeInstance || id.Generation <= prev.Generation) {
		return errors.New("expected a fresh DS generation in the same runtime")
	}
	*prev = id
	s.report[name+"_session"] = id
	if name == "beacon" || name == "buttons" {
		return s.withInput(ctx, id, name)
	}
	frame, err := s.observe(ctx, id, name, expected, 0)
	if err != nil {
		return err
	}
	switch name {
	case "regatta":
		_, err = s.observe(ctx, id, "regatta-wave", regattaRGB[1], frame.Meta.Sequence)
	case "parquet":
		// Check the held front list again after the three FV56 slots
		// have been reused. observe requires a strictly newer sequence.
		const gap = 30
		if frame.Meta.Sequence > math.MaxUint32-gap {
			return errors.New("Parquet frame sequence would wrap")
		}
		_, err = s.observe(ctx, id, "parquet-repeat", expected, frame.Meta.Sequence+gap-1)
	}
	return err
}

// PCM2 reports 128 stereo pairs per tap block. The agent can batch
// adjacent blocks in one FESA chunk. Keep the stream open across the
// input so a one-frame hit is still present when its picture arrives.
type beaconAudio struct {
	FirstBlock, LastBlock                              uint32
	Quiet, InFlight, Observed, Start, Samples, Changes int
}

func (s *smoke) checkAudio(ctx context.Context, id protocol.RuntimeInputIdentity, action string, hit bool, lastBlock *uint32, press func() error) error {
	stream, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	response, err := s.client.OpenAudioStream(stream, protocol.AudioStreamOptions{Format: protocol.AudioStreamFormatFESA})
	if err != nil {
		return err
	}
	defer response.Body.Close()
	headers := response.Header
	if headers.Get(protocol.AudioStreamSourceHeader) != "pcm2" ||
		headers.Get(protocol.DisplayFrameCoreIDHeader) != protocol.NDSCore ||
		headers.Get(protocol.DisplayFramePackageIDHeader) != id.PackageID ||
		headers.Get(protocol.DisplayFrameGenerationHeader) != fmt.Sprint(id.Generation) ||
		headers.Get(protocol.AudioStreamSampleRateHeader) != "48000" ||
		headers.Get(protocol.AudioStreamChannelsHeader) != "2" ||
		headers.Get(protocol.AudioStreamSampleFormatHeader) != "s16le" {
		return errors.New("wrong PCM2 source, session or format")
	}
	var a beaconAudio
	if err := a.measure(response.Body, headers.Get(protocol.AudioStreamSequenceHeader), *lastBlock, hit, press); err != nil {
		return err
	}
	live, err := s.client.Status(ctx)
	if err != nil || !session(live, s.in) || *live.RuntimeInput != id {
		return fmt.Errorf("lost DS generation after PCM2 check: %v", err)
	}
	*lastBlock = a.LastBlock
	s.report[action+"_audio"] = a
	return nil
}

// Position of the first PCM2 tap after the noise starts, in units
// of 1/beaconBusHz of a 48 kHz pair. Both dividers use the same
// 100 MHz clock, so one phase must explain the entire burst.
const beaconBusHz int64 = 33513982

type tapPhase struct{ low, high int64 }

// At a transition the preceding tap still has the old sign. The
// next tap has the new sign. Allow two fabric clocks (0.00096 pair)
// for rounding the guest and PCM2 dividers to rising edges.
func (p tapPhase) intersect(busTicks int64, pair int) (tapPhase, bool) {
	const jitter = (2*protocol.AudioSampleRate*beaconBusHz + 99999999) / 100000000
	delta := busTicks*protocol.AudioSampleRate - int64(pair)*beaconBusHz
	p.low = max(p.low, delta-jitter)
	p.high = min(p.high, delta+beaconBusHz+jitter)
	return p, p.low < p.high
}

// A frame spans 547 or 548 DAC ticks. Starting the noise costs two.
// The guest poll and mixer may straddle a sample at either boundary.
func (p tapPhase) canStop(pairs int) bool {
	for ticks := int64(544); ticks <= 547; ticks++ {
		if _, ok := p.intersect(ticks*1024, pairs); ok {
			return true
		}
	}
	return false
}

// ARM7 starts channel 14 with timer 0xfc00. One noise bit lasts
// 2048 bus ticks. The first 15 signs are 14 negatives and a positive,
// then b[n+15] = b[n] XOR b[n+1]. Count pairs from the first nonzero
// sample so the wall time of the press has no effect on the check.
func beaconEdges() []int64 {
	var edges []int64
	signs := uint16(0x3fff)
	for bit := int64(1); ; bit++ {
		ticks := bit * 2048
		if ticks*protocol.AudioSampleRate >= 803*beaconBusHz {
			return edges
		}
		change := (signs ^ (signs >> 1)) & 1
		if change != 0 {
			edges = append(edges, ticks)
		}
		signs = signs>>1 | change<<14
	}
}

func (a *beaconAudio) measure(body io.Reader, sequence string, lastBlock uint32, hit bool, press func() error) error {
	var last protocol.RawAudioStreamHeader
	var previous int16
	edges := beaconEdges()
	phase := tapPhase{high: beaconBusHz}
	const quietPairs = protocol.AudioSampleRate / 10
	want := 7 * quietPairs
	for a.Observed < want {
		var raw [protocol.RawAudioStreamHeaderBytes]byte
		if _, err := io.ReadFull(body, raw[:]); err != nil {
			return err
		}
		h, err := protocol.DecodeRawAudioStreamHeader(raw)
		if err != nil {
			return err
		}
		if h.SampleRate != protocol.AudioSampleRate || h.Channels != 2 || h.MonoNS == 0 || h.FirstSequence == 0 ||
			h.Sequence < h.FirstSequence || uint64(h.Sequence-h.FirstSequence+1)*512 != uint64(h.PayloadBytes) {
			return fmt.Errorf("invalid PCM2 batch %+v", h)
		}
		if last.Sequence == 0 {
			// The tap continues across inputs. Reopening on its newest
			// silent block is valid, rewinding into the previous hit is not.
			if h.FirstSequence < lastBlock || sequence != fmt.Sprint(h.Sequence) {
				return errors.New("stale first PCM2 chunk")
			}
			a.FirstBlock = h.FirstSequence
		} else if !h.Follows(last) || h.MonoNS < last.MonoNS {
			return fmt.Errorf("PCM2 gap or stale chunk after block %d", last.Sequence)
		}
		last = h
		a.LastBlock = h.Sequence
		data := make([]byte, h.PayloadBytes)
		if _, err := io.ReadFull(body, data); err != nil {
			return err
		}
		if a.Quiet < quietPairs {
			if len(bytes.Trim(data, "\x00")) != 0 {
				return errors.New("not silent before input")
			}
			a.Quiet += len(data) / 4
			if a.Quiet >= quietPairs {
				// The tap continues while SendEvent waits for a receipt.
				// Check those samples too, then allow the full 700 ms
				// after the acknowledgement, even for a silent reset.
				before := time.Now()
				if err := press(); err != nil {
					return err
				}
				a.InFlight = int((time.Since(before)*protocol.AudioSampleRate + time.Second - 1) / time.Second)
				want += a.InFlight
			}
			continue
		}
		for i := 0; i < len(data); i += 4 {
			l := int16(binary.LittleEndian.Uint16(data[i:]))
			r := int16(binary.LittleEndian.Uint16(data[i+2:]))
			a.Observed++
			if l == 0 && r == 0 {
				continue
			}
			// Centered noise at 1/16 volume, rounded down by the 10-bit DAC.
			if !hit || l != r || (l != -1024 && l != 960) {
				return fmt.Errorf("unexpected stereo pair (%d,%d)", l, r)
			}
			if a.Samples == 0 {
				if l >= 0 {
					return errors.New("wrong noise polarity")
				}
				a.Start = a.Observed
			} else if a.Observed != a.Start+a.Samples {
				return errors.New("interrupted or repeated hit")
			} else if l != previous {
				if a.Changes >= len(edges) {
					return fmt.Errorf("extra noise transition at pair %d", a.Samples)
				}
				var ok bool
				phase, ok = phase.intersect(edges[a.Changes], a.Samples)
				if !ok {
					return fmt.Errorf("unexpected noise transition %d at pair %d", a.Changes+1, a.Samples)
				}
				a.Changes++
			}
			a.Samples++
			previous = l
		}
	}
	// One guest frame yields about 800 pairs. The oscillator changes
	// sign 83 times. Allow the mixer and 48 kHz tap to differ in phase.
	if hit && (a.Samples < 797 || a.Samples > 803 || a.Changes != 83 || !phase.canStop(a.Samples) || a.Observed-(a.Start+a.Samples-1) < quietPairs) {
		return fmt.Errorf("wrong hit duration, sign changes or trailing silence %+v", a)
	}
	return nil
}

func (s *smoke) withInput(ctx context.Context, id protocol.RuntimeInputIdentity, name string) (err error) {
	if err = s.pad.AttachInput(ctx, host.RemoteInputAttachment{Core: protocol.NDSCore, Ports: true, NDSTouch: id}); err != nil {
		return err
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		err = errors.Join(err, s.pad.Detach(cleanup, "session_stop"))
	}()
	// Only the generation-bound launcher source can send a pen. Its
	// SendEvent requires a sink receipt for both presses and releases.
	source, err := s.pad.ClaimSource(s.pad.Status().SessionID)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, source.Close()) }()
	if name == "buttons" {
		return s.buttons(ctx, id, source)
	}
	f, err := s.observe(ctx, id, "boot", beaconRGB[0], 0)
	if err != nil {
		return err
	}
	// Pad 5 centre (192,128) on the lower LCD in the default stacked
	// 480x720 picture, at (400,0) in the 1280x720 canvas.
	up := remoteinput.Event{Device: remoteinput.DeviceNDSTouch, Kind: remoteinput.KindNDSTouch, Action: remoteinput.ActionAbsolute}
	down := up
	down.Code, down.Value = 1, 760|600<<16
	var lastBlock uint32
	for _, step := range []struct {
		name           string
		press, release remoteinput.Event
		score          int
	}{
		{"a-score", remoteinput.EventForCode(remoteinput.ButtonB, remoteinput.ActionPress), remoteinput.EventForCode(remoteinput.ButtonB, remoteinput.ActionRelease), 1},
		{"pen-score", down, up, 2},
		{"b-reset", remoteinput.EventForCode(remoteinput.ButtonA, remoteinput.ActionPress), remoteinput.EventForCode(remoteinput.ButtonA, remoteinput.ActionRelease), 0},
	} {
		// Beacon responds only to edges. Hold the input while reading
		// the tap, then check the new score. A slow FV56 capture must
		// not stall the stream. Release even on a bad sound or frame.
		pressed := false
		err = s.checkAudio(ctx, id, step.name, step.score != 0, &lastBlock, func() error {
			sendErr := source.SendEvent(ctx, step.press, time.Now())
			pressed = sendErr == nil
			return sendErr
		})
		if err == nil {
			f, err = s.observe(ctx, id, step.name, beaconRGB[step.score], f.Meta.Sequence)
		}
		if pressed {
			release, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			err = errors.Join(err, source.SendEvent(release, step.release, time.Now()))
			cancel()
		}
		if err != nil {
			return fmt.Errorf("%s input, picture or audio: %w", step.name, err)
		}
	}
	return nil
}

// The guest displays bit 14 plus the twelve active-high keys and pen.
// Match the board's RGB555 to FV56 conversion on both LCDs.
func keysRGB(mask uint16) string {
	color := mask | 0x4000
	r, g, b := byte(color&31), byte(color>>5&31), byte(color>>10&31)
	g = g<<1 | g>>4
	return digestOf(bytes.Repeat([]byte{r<<3 | r>>2, g<<2 | g>>4, b<<3 | b>>2}, 512*192))
}

func (s *smoke) buttons(ctx context.Context, id protocol.RuntimeInputIdentity, source host.RemoteInputEventSource) error {
	f, err := s.observe(ctx, id, "buttons", keysRGB(0), 0)
	if err != nil {
		return err
	}
	send := func(name string, event remoteinput.Event, want uint16) error {
		if err := source.SendEvent(ctx, event, time.Now()); err != nil {
			return fmt.Errorf("%s input: %w", name, err)
		}
		f, err = s.observe(ctx, id, name, keysRGB(want), f.Meta.Sequence)
		return err
	}
	// These are DS KEYINPUT and EXTKEYIN positions, independent of
	// the host button numbering. The host names a pad's buttons by place, so
	// the DS's A, on the right, is ButtonB. Check the release after every press.
	for _, k := range []struct {
		name string
		code remoteinput.Code
		mask uint16
	}{
		{"x", remoteinput.ButtonY, 1 << 10}, {"y", remoteinput.ButtonX, 1 << 11},
		{"l", remoteinput.ButtonL, 1 << 9}, {"r", remoteinput.ButtonR, 1 << 8},
		{"a", remoteinput.ButtonB, 1}, {"b", remoteinput.ButtonA, 2},
		{"select", remoteinput.ButtonSelect, 4}, {"start", remoteinput.ButtonStart, 8},
		{"right", remoteinput.ButtonDPadRight, 16}, {"left", remoteinput.ButtonDPadLeft, 32},
		{"up", remoteinput.ButtonDPadUp, 64}, {"down", remoteinput.ButtonDPadDown, 128},
	} {
		if err := send("key-"+k.name, remoteinput.EventForCode(k.code, remoteinput.ActionPress), k.mask); err != nil {
			return err
		}
		if err := send("release-"+k.name, remoteinput.EventForCode(k.code, remoteinput.ActionRelease), 0); err != nil {
			return err
		}
	}
	// Exercise the second port while the first and the stylus are held.
	// Clearing one port must leave the other port and the stylus alone.
	y := remoteinput.EventForCode(remoteinput.ButtonX, remoteinput.ActionPress)
	y.Player = 1
	pen := remoteinput.Event{Device: remoteinput.DeviceNDSTouch, Kind: remoteinput.KindNDSTouch, Action: remoteinput.ActionAbsolute}
	down := pen
	down.Code, down.Value = 1, 760|600<<16
	if err := send("chord-pen", down, 0x1000); err != nil {
		return err
	}
	if err := send("chord-l", remoteinput.EventForCode(remoteinput.ButtonL, remoteinput.ActionPress), 0x1200); err != nil {
		return err
	}
	if err := send("chord-ly", y, 0x1a00); err != nil {
		return err
	}
	if err := send("chord-y", remoteinput.EventForCode(remoteinput.ButtonL, remoteinput.ActionRelease), 0x1800); err != nil {
		return err
	}
	if err := send("chord-lift", pen, 0x800); err != nil {
		return err
	}
	y.Action = remoteinput.ActionRelease
	return send("chord-clear", y, 0)
}

func run(in inputs, report map[string]any) error {
	if os.Getenv("DE25_POOL_HELD") != "1" || os.Getenv("DE25_SERIAL") == "" || os.Getenv("DE25_SERIAL") != os.Getenv("SERIAL") ||
		os.Getenv("DE25_CLAIM_TOKEN") == "" || os.Getenv("KIT") == "" {
		return errors.New("expected the DE25 pool claim for this runner")
	}
	cfg, err := fogcast.LoadConfig(os.Getenv("C_CONFIG"))
	if err != nil || len(cfg.Targets) != 1 {
		return errors.New("invalid private runner configuration")
	}
	target := cfg.Targets[0]
	if !target.Enabled || target.Name != "de25" || target.TargetID == "" || target.TargetID != os.Getenv("TARGET_ID") ||
		target.Address != "http://"+os.Getenv("ADDR")+":8182" {
		return errors.New("private target differs from DE25 runner")
	}
	base, err := url.Parse(target.Address)
	if err != nil {
		return err
	}
	transport := &http.Client{Transport: &http.Transport{}, Timeout: 5 * time.Minute}
	lease := targetclient.NewKitLease(base, target.Agent, transport, "fogcast@nds-smoke", "DS package check")
	client := targetclient.NewClient(base, target.Agent, transport).WithKitLease(lease)
	// An attach failure can invoke a background detach. Bound that
	// request separately so the runner has time to Stop and restore.
	control := &http.Client{Transport: transport.Transport, Timeout: 5 * time.Second}
	bridge, err := host.NewHTTPBridgeStarter(host.HTTPBridgeStarterConfig{KitLease: lease, BaseURL: base, Token: target.Agent, HTTPClient: control})
	if err != nil {
		return err
	}
	input, err := host.NewRemoteInput(host.RemoteInputConfig{Starter: bridge})
	if err != nil {
		return err
	}
	defer input.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 7*time.Minute)
	defer cancel()
	health, err := client.Health(ctx)
	if err != nil || !health.Ready || health.TargetID != target.TargetID || health.Software == nil ||
		health.Software.ActiveBundle == "" || health.Software.ActiveBundle != os.Getenv("C_BUNDLE") {
		return fmt.Errorf("DE25 target or active software changed: %v", err)
	}
	report["active_bundle"] = health.Software.ActiveBundle
	s := smoke{client, input, in, os.Getenv("C_OUT"), report}
	return s.play(ctx)
}

func main() {
	pkg, digest := os.Getenv("C_PKG"), os.Getenv("C_PKG_SHA256")
	in, err := readInputs(pkg, digest, os.Getenv("C_NDS_DIR"))
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(3)
	}
	if len(os.Args) == 2 && os.Args[1] == "--preflight" {
		return
	}
	if len(os.Args) != 1 || os.Getenv("C_OUT") == "" {
		os.Exit(3)
	}
	report := map[string]any{"kit": os.Getenv("KIT"), "head": os.Getenv("C_HEAD"), "package_id": in.PackageID,
		"core_id": protocol.NDSCore, "archive_sha256": digest, "card_sha256": cardSHA["touch"], "save_card_sha256": cardSHA["save"],
		"companion_card_sha256": cardSHA["companion"], "flash_card_sha256": cardSHA["flash"],
		"kites_card_sha256": cardSHA["kites"], "ribbons_card_sha256": cardSHA["ribbons"], "loopback_card_sha256": cardSHA["loopback"],
		"capacity_card_sha256": cardSHA["capacity"], "regatta_card_sha256": cardSHA["regatta"], "clock_card_sha256": cardSHA["clock"],
		"wdepth_card_sha256": cardSHA["wdepth"], "buttons_card_sha256": cardSHA["buttons"],
		"parquet_card_sha256": cardSHA["parquet"],
		"software_revision":   os.Getenv("C_SOFTWARE_HEAD"),
		"serial":              os.Getenv("SERIAL"), "target_id": os.Getenv("TARGET_ID"), "build_id": in.Descriptor.Build.ID,
		"build_revision": in.Descriptor.Build.Revision, "family_revision": in.Descriptor.Source.Revision, "verdict": "PASS"}
	err = run(in, report)
	if err != nil {
		report["verdict"] = "FAIL"
		report["failure"] = err.Error()
	}
	data, _ := json.MarshalIndent(report, "", "  ")
	fmt.Println(string(data))
	if e := os.WriteFile(filepath.Join(os.Getenv("C_OUT"), "result.json"), append(data, '\n'), 0600); e != nil {
		fmt.Fprintln(os.Stderr, e)
		os.Exit(1)
	}
	if err != nil {
		os.Exit(1)
	}
}
