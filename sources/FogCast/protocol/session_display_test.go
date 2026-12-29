package protocol

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestSessionDisplayAdmitsDE25AllocatedComputerWithoutReservedDDR(t *testing.T) {
	b := DevelopmentMediaBinding{PackageID: strings.Repeat("a", 64), Generation: 3}
	p := CorePackageStatus{PackageID: b.PackageID, Generation: b.Generation,
		ABI: RuntimeContract{ID: "fes.computer", Major: 1},
		ActiveInterfaces: []RuntimeInterface{
			{ID: "fes.media.zx81-tape", Major: 1},
			{ID: "fes.video.session-display", Major: 1},
			{ID: "fes.fabric.video.display-plane", Major: 1},
			{ID: "fes.fabric.de25-scanout", Major: 1, Minor: 3},
		},
		MediaUnits: []MediaUnitStatus{{Unit: 0, Interface: Zx81TapeInterface(),
			MinBytes: 1, MaxBytes: 16384, ChunkBytes: 512, State: MediaUnitReady}},
	}
	s := Status{State: StateActive, Development: true, CorePackage: &p}
	if !SessionDisplayCapable(&p) || !b.MatchesSessionDisplay(s) {
		t.Fatal("observed DE25 allocated display rejected without DE10 reserved DDR")
	}
	for name, mutate := range map[string]func(*CorePackageStatus){
		"no session plane":    func(p *CorePackageStatus) { p.ActiveInterfaces[1].ID = "missing" },
		"no display plane":    func(p *CorePackageStatus) { p.ActiveInterfaces[2].ID = "missing" },
		"no allocation":       func(p *CorePackageStatus) { p.ActiveInterfaces[3].ID = "missing" },
		"old scanout":         func(p *CorePackageStatus) { p.ActiveInterfaces[3].Minor = 2 },
		"new scanout":         func(p *CorePackageStatus) { p.ActiveInterfaces[3].Minor = 4 },
		"new display plane":   func(p *CorePackageStatus) { p.ActiveInterfaces[2].Minor = 1 },
		"application ABI":     func(p *CorePackageStatus) { p.ABI.ID = "fes.application" },
		"replaced generation": func(p *CorePackageStatus) { p.Generation++ },
	} {
		t.Run(name, func(t *testing.T) {
			copy := p
			copy.ActiveInterfaces = append([]RuntimeInterface(nil), p.ActiveInterfaces...)
			mutate(&copy)
			s.CorePackage = &copy
			if b.MatchesSessionDisplay(s) {
				t.Fatal("incomplete or changed allocated display admitted")
			}
		})
	}
}

func TestSessionDisplayRequiresObservedCapabilityAndExactLiveBinding(t *testing.T) {
	b := DevelopmentMediaBinding{PackageID: strings.Repeat("a", 64), Generation: 9}
	p := &CorePackageStatus{PackageID: b.PackageID, Generation: b.Generation,
		ABI:              RuntimeContract{ID: "fes.simple-computer", Major: 1},
		ActiveInterfaces: []RuntimeInterface{{ID: "fes.media.blob", Major: 1}, {ID: "fes.memory.hps-ddr", Major: 1}, {ID: "fes.video.session-display", Major: 1}}}
	s := Status{State: StateActive, Development: true, CorePackage: p}
	if !b.MatchesSessionDisplay(s) {
		t.Fatal("observed active session rejected")
	}
	p.Generation++
	if b.MatchesSessionDisplay(s) {
		t.Fatal("replacement generation admitted")
	}
	p.Generation--
	p.ActiveInterfaces = p.ActiveInterfaces[:2]
	if SessionDisplayCapable(p) || b.MatchesSessionDisplay(s) {
		t.Fatal("DDR alone granted launcher display")
	}
	p.ActiveInterfaces = append(p.ActiveInterfaces, RuntimeInterface{ID: "fes.video.session-display", Major: 1, Minor: 1})
	if SessionDisplayCapable(p) {
		t.Fatal("unknown display version admitted")
	}
	tape := Zx81TapeInterface()
	computer := &CorePackageStatus{PackageID: b.PackageID, Generation: b.Generation,
		ABI: RuntimeContract{ID: "fes.computer", Major: 1},
		ActiveInterfaces: []RuntimeInterface{
			{ID: tape.ID, Major: tape.Major, Minor: tape.Minor},
			{ID: "fes.memory.hps-ddr", Major: 1},
			{ID: "fes.video.session-display", Major: 1},
		}}
	cs := Status{State: StateActive, Development: true, CorePackage: computer}
	if !SessionDisplayCapable(computer) || !b.MatchesSessionDisplay(cs) {
		t.Fatal("fes.computer ZX81 plane was not admitted")
	}
	computer.ActiveInterfaces = computer.ActiveInterfaces[:1]
	if SessionDisplayCapable(computer) || b.MatchesSessionDisplay(cs) {
		t.Fatal("tape unit alone granted launcher display")
	}
}

// Hosts and kits ship separately. A request names focus only for a surround,
// so a launcher open or a close reads the same to a peer that predates focus,
// and a request without focus means what visibility alone used to mean.
func TestSessionDisplayFocusDefaultsFromVisibility(t *testing.T) {
	for _, c := range []struct {
		display SessionDisplay
		wire    string
	}{
		{SessionDisplayFocused, `{"visible":true}`},
		{SessionDisplayClosed, `{"visible":false}`},
		{SessionDisplayShown, `{"visible":true,"focus":"machine"}`},
	} {
		raw, err := json.Marshal(NewSessionDisplayRequest(c.display))
		if err != nil || string(raw) != c.wire {
			t.Fatalf("%+v encoded %s, want %s", c.display, raw, c.wire)
		}
		var request SessionDisplayRequest
		if err := json.Unmarshal(raw, &request); err != nil {
			t.Fatal(err)
		}
		if got, ok := request.Display(); !ok || got != c.display {
			t.Fatalf("%s decoded %+v %v", raw, got, ok)
		}
	}
	// Only an omitted focus takes the default. A null or empty focus names no
	// owner, so it is refused like an unknown one.
	for _, wire := range []string{`{}`, `{"visible":false,"focus":"launcher"}`, `{"visible":true,"focus":"menu"}`,
		`{"visible":true,"focus":null}`, `{"visible":true,"focus":""}`, `{"visible":false,"focus":null}`, `{"visible":false,"focus":""}`} {
		var request SessionDisplayRequest
		if json.Unmarshal([]byte(wire), &request) != nil {
			continue
		}
		if _, ok := request.Display(); ok {
			t.Fatalf("%s admitted", wire)
		}
	}
}

func TestSessionDisplayAdmitsOnlyObservedSupportedComputerMedia(t *testing.T) {
	for _, tc := range []struct {
		contract           RuntimeContract
		minBytes, maxBytes uint32
	}{
		{Apple2FloppyInterface(), 143360, 143360},
		{C64DiskInterface(), 174848, 174848},
		{AtariStFloppyInterface(), 737280, 737280},
		{SpectrumTapeInterface(), uint32(SpectrumTapeMinBytes), uint32(SpectrumTapeMaxBytes)},
	} {
		t.Run(tc.contract.ID, func(t *testing.T) {
			b := DevelopmentMediaBinding{PackageID: strings.Repeat("a", 64), Generation: 9}
			p := &CorePackageStatus{PackageID: b.PackageID, Generation: b.Generation, ABI: RuntimeContract{ID: "fes.computer", Major: 1},
				ActiveInterfaces: []RuntimeInterface{{ID: tc.contract.ID, Major: tc.contract.Major, Minor: tc.contract.Minor}, {ID: "fes.memory.hps-ddr", Major: 1}, {ID: "fes.video.session-display", Major: 1}},
				MediaUnits:       []MediaUnitStatus{{Unit: 0, Interface: tc.contract, MinBytes: tc.minBytes, MaxBytes: tc.maxBytes, ChunkBytes: 512, State: MediaUnitEmpty}}}
			s := Status{State: StateActive, Development: true, CorePackage: p}
			if !b.MatchesSessionDisplay(s) {
				t.Fatal("supported observed unit rejected")
			}
			p.Generation++
			if b.MatchesSessionDisplay(s) {
				t.Fatal("replacement generation admitted")
			}
			p.Generation--
			for _, mutate := range []func(*CorePackageStatus){
				func(p *CorePackageStatus) { p.MediaUnits = nil },
				func(p *CorePackageStatus) { p.MediaUnits[0].ChunkBytes = 0 },
				func(p *CorePackageStatus) { p.ActiveInterfaces = p.ActiveInterfaces[1:] },
				func(p *CorePackageStatus) { p.ActiveInterfaces = p.ActiveInterfaces[:2] },
				func(p *CorePackageStatus) { p.ActiveInterfaces[1].Minor = 1 },
				func(p *CorePackageStatus) {
					p.MediaUnits[0].Interface = RuntimeContract{ID: "fes.media.unknown", Major: 1}
					p.ActiveInterfaces[0] = RuntimeInterface{ID: "fes.media.unknown", Major: 1}
				},
			} {
				copy := *p
				copy.MediaUnits = CloneMediaUnits(p.MediaUnits)
				copy.ActiveInterfaces = append([]RuntimeInterface(nil), p.ActiveInterfaces...)
				mutate(&copy)
				s.CorePackage = &copy
				if b.MatchesSessionDisplay(s) {
					t.Fatalf("incomplete or unsupported media/display identity admitted: %+v", copy)
				}
			}
		})
	}
}

// A running application machine, such as the Coleco native shell, has no
// removable media. Its observed plane and DDR are the whole admission.
func TestSessionDisplayAdmitsAnApplicationMachineWithoutMedia(t *testing.T) {
	b := DevelopmentMediaBinding{PackageID: strings.Repeat("c", 64), Generation: 4}
	p := &CorePackageStatus{PackageID: b.PackageID, Generation: b.Generation, ABI: RuntimeContract{ID: "fes.application", Major: 1},
		ActiveInterfaces: []RuntimeInterface{{ID: "fes.gamepad.ports", Major: 1}, {ID: "fes.memory.hps-ddr", Major: 1}, {ID: "fes.video.session-display", Major: 1}}}
	s := Status{State: StateActive, Development: true, CorePackage: p}
	if !SessionDisplayCapable(p) || !b.MatchesSessionDisplay(s) {
		t.Fatal("application machine with an observed plane rejected")
	}
	for name, mutate := range map[string]func(*CorePackageStatus){
		"no plane":          func(p *CorePackageStatus) { p.ActiveInterfaces = p.ActiveInterfaces[:2] },
		"no DDR":            func(p *CorePackageStatus) { p.ActiveInterfaces = append(p.ActiveInterfaces[:1], p.ActiveInterfaces[2]) },
		"newer plane minor": func(p *CorePackageStatus) { p.ActiveInterfaces[2].Minor = 1 },
		"other ABI":         func(p *CorePackageStatus) { p.ABI = RuntimeContract{ID: "fes.simple-game", Major: 1} },
		"replaced":          func(p *CorePackageStatus) { p.Generation++ },
	} {
		copy := *p
		copy.ActiveInterfaces = append([]RuntimeInterface(nil), p.ActiveInterfaces...)
		mutate(&copy)
		s.CorePackage = &copy
		if b.MatchesSessionDisplay(s) {
			t.Fatalf("%s admitted", name)
		}
	}
}

// The pc386 hard disk is unit 0 on fes.computer 1.1. A DE10 package admits
// the 128 MiB window disk with reserved DDR; a DE25 package admits the 2 GiB
// paged disk on its allocated scanout. Either size on the other transport, or
// the disk on fes.computer 1.0, is not the observed pc386 identity.
func TestSessionDisplayAdmitsObservedPc386HardDisk(t *testing.T) {
	disk := AtaDiskInterface()
	diskActive := RuntimeInterface{ID: disk.ID, Major: disk.Major, Minor: disk.Minor}
	paged := De25AtaPagedInterface()
	pagedActive := RuntimeInterface{ID: paged.ID, Major: paged.Major, Minor: paged.Minor}
	for _, tc := range []struct {
		name     string
		active   []RuntimeInterface
		maxBytes int64
	}{
		{"de10 window", []RuntimeInterface{diskActive, {ID: "fes.memory.hps-ddr", Major: 1}, {ID: "fes.video.session-display", Major: 1}}, AtaDiskMaxBytes},
		{"de25 paged", []RuntimeInterface{diskActive, pagedActive, {ID: "fes.video.session-display", Major: 1},
			{ID: "fes.fabric.video.display-plane", Major: 1}, {ID: "fes.fabric.de25-scanout", Major: 1, Minor: 3}}, AtaDiskPagedMaxBytes},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := DevelopmentMediaBinding{PackageID: strings.Repeat("d", 64), Generation: 11}
			noSave := false
			p := &CorePackageStatus{PackageID: b.PackageID, Generation: b.Generation, ABI: RuntimeContract{ID: "fes.computer", Major: 1, Minor: 1},
				ActiveInterfaces: tc.active,
				MediaUnits: []MediaUnitStatus{{Unit: AtaDiskUnit, Interface: disk, MinBytes: uint32(AtaDiskMinBytes),
					MaxBytes: uint32(tc.maxBytes), ChunkBytes: AtaDiskChunkBytes, State: MediaUnitEmpty, Saveable: &noSave}}}
			s := Status{State: StateActive, Development: true, CorePackage: p}
			if !SessionDisplayCapable(p) || !b.MatchesSessionDisplay(s) {
				t.Fatal("observed pc386 hard-disk session rejected")
			}
			for name, mutate := range map[string]func(*CorePackageStatus){
				"fes.computer 1.0": func(p *CorePackageStatus) { p.ABI.Minor = 0 },
				"wrong ceiling": func(p *CorePackageStatus) {
					if tc.maxBytes == AtaDiskMaxBytes {
						p.MediaUnits[0].MaxBytes = uint32(AtaDiskPagedMaxBytes)
					} else {
						p.MediaUnits[0].MaxBytes = uint32(AtaDiskMaxBytes)
					}
				},
				"disk not active": func(p *CorePackageStatus) { p.ActiveInterfaces = p.ActiveInterfaces[1:] },
				"no unit":         func(p *CorePackageStatus) { p.MediaUnits = nil },
				"other unit":      func(p *CorePackageStatus) { p.MediaUnits[0].Unit = 1 },
				"replaced":        func(p *CorePackageStatus) { p.Generation++ },
			} {
				copy := *p
				copy.MediaUnits = CloneMediaUnits(p.MediaUnits)
				copy.ActiveInterfaces = append([]RuntimeInterface(nil), p.ActiveInterfaces...)
				mutate(&copy)
				s.CorePackage = &copy
				if b.MatchesSessionDisplay(s) {
					t.Fatalf("%s admitted: %+v", name, copy)
				}
			}
		})
	}
}

func TestSessionDisplayAdmitsMisterShell(t *testing.T) {
	b := DevelopmentMediaBinding{PackageID: strings.Repeat("a", 64), Generation: 5}
	p := CorePackageStatus{
		PackageID:  b.PackageID,
		Generation: b.Generation,
		ABI:        RuntimeContract{ID: "fes.mister-shell", Major: 1, Minor: 3},
		ActiveInterfaces: []RuntimeInterface{
			{ID: "fes.video.session-display", Major: 1},
			{ID: "fes.fabric.video.display-plane", Major: 1},
			{ID: "fes.fabric.de25-scanout", Major: 1, Minor: 3},
			{ID: "fes.memory.hps-ddr", Major: 1},
		},
	}
	s := Status{State: StateActive, Development: true, CorePackage: &p}
	if !SessionDisplayCapable(&p) || !b.MatchesSessionDisplay(s) {
		t.Fatal("observed fes.mister-shell 1.3 display rejected")
	}
	p.ActiveInterfaces = p.ActiveInterfaces[:2]
	if SessionDisplayCapable(&p) {
		t.Fatal("incomplete fes.mister-shell display admitted without DDR/scanout")
	}
}

func TestModel3SessionDisplayWithoutRemovableMedia(t *testing.T) {
	b := DevelopmentMediaBinding{PackageID: strings.Repeat("a", 64), Generation: 3}
	p := CorePackageStatus{
		PackageID: b.PackageID, Generation: b.Generation,
		CoreID: "test.arcade", ProgrammingProfile: Model3Profile,
		ABI: RuntimeContract{ID: "fes.computer", Major: 1},
		ActiveInterfaces: []RuntimeInterface{
			{ID: Model3LoaderInterface, Major: 1},
			{ID: "fes.memory.hps-ddr", Major: 1},
			{ID: "fes.fabric.de25-hps-window", Major: 1},
			{ID: "fes.video.session-display", Major: 1},
			{ID: "fes.fabric.video.display-plane", Major: 1},
			{ID: "fes.fabric.de25-scanout", Major: 1, Minor: 3},
		},
	}
	s := Status{State: StateActive, Development: true, CorePackage: &p}
	if !b.MatchesSessionDisplay(s) {
		t.Fatal("Model 3 display rejected without a removable medium")
	}
	p.CoreID = Model3Core
	for i, iface := range p.ActiveInterfaces {
		if iface.ID == "fes.fabric.de25-scanout" {
			continue // DDR already satisfies the generic session display check.
		}
		p.ActiveInterfaces[i].Major++
		if b.MatchesSessionDisplay(s) {
			t.Errorf("admitted incompatible %s", iface.ID)
		}
		p.ActiveInterfaces[i] = iface
	}
	p.ActiveInterfaces[0].ID = "unrelated.loader"
	if b.MatchesSessionDisplay(s) {
		t.Error("core name and display plane alone admitted an unrelated loader")
	}
	p.ActiveInterfaces[0].ID = Model3LoaderInterface
	p.ProgrammingProfile = "de10-linux-computer-v1"
	if b.MatchesSessionDisplay(s) {
		t.Error("admitted a different programming profile")
	}
	p.ProgrammingProfile = Model3Profile
	b.Generation++
	if b.MatchesSessionDisplay(s) {
		t.Error("stale generation admitted")
	}
}

func TestSessionDisplayCDOnlyComputer(t *testing.T) {
	b := DevelopmentMediaBinding{PackageID: strings.Repeat("a", 64), Generation: 5}
	cd := AtapiCdInterface()
	p := &CorePackageStatus{CoreID: "fes.cdi", PackageID: b.PackageID, Generation: b.Generation,
		ABI:              RuntimeContract{ID: "fes.computer", Major: 1, Minor: 1},
		ActiveInterfaces: []RuntimeInterface{{ID: "fes.video.session-display", Major: 1}, {ID: "fes.memory.hps-ddr", Major: 1}, {ID: cd.ID, Major: cd.Major}},
		MediaUnits:       []MediaUnitStatus{{Unit: AtapiCdUnit, Interface: cd, MinBytes: uint32(AtapiCdMinBytes), MaxBytes: uint32(AtapiCdMaxBytes), ChunkBytes: AtapiCdSectorBytes}},
	}
	s := Status{State: StateActive, Development: true, CorePackage: p}
	for _, state := range []string{MediaUnitEmpty, MediaUnitLoading, MediaUnitReady} {
		p.MediaUnits[0].State = state
		if !b.MatchesSessionDisplay(s) {
			t.Fatalf("CD-only display rejected with drive %s", state)
		}
	}
	for name, change := range map[string]func(*CorePackageStatus){
		"stale generation":        func(q *CorePackageStatus) { q.Generation++ },
		"wrong limits":            func(q *CorePackageStatus) { q.MediaUnits[0].MaxBytes-- },
		"inactive drive":          func(q *CorePackageStatus) { q.ActiveInterfaces = q.ActiveInterfaces[:2] },
		"wrong ABI":               func(q *CorePackageStatus) { q.ABI.Minor = 0 },
		"invalid companion drive": func(q *CorePackageStatus) { q.MediaUnits = append(q.MediaUnits, MediaUnitStatus{}) },
	} {
		q := *p
		q.MediaUnits = append([]MediaUnitStatus(nil), p.MediaUnits...)
		change(&q)
		s.CorePackage = &q
		if b.MatchesSessionDisplay(s) {
			t.Errorf("accepted %s", name)
		}
	}
}
