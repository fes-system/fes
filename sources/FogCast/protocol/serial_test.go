package protocol

import (
	"net/http"
	"testing"

	"github.com/fes-system/fes/sources/software/corepackage"
)

func TestSerialSettingsValidation(t *testing.T) {
	t.Parallel()
	norm, err := (SerialSettings{}).Normalized()
	if err != nil || norm.Mode != "off" {
		t.Fatalf("empty normalize = %+v %v", norm, err)
	}
	for _, good := range []SerialSettings{
		{Mode: "off"},
		{Mode: "modem"},
		{Mode: "modem", ListenPort: 2323, TurboBaud: true},
		{Mode: "tcp_client", Remote: "127.0.0.1:2323"},
		{Mode: "tcp_client", Remote: "[::1]:6400", TurboBaud: true},
		{Mode: "tcp_listen", ListenPort: 5000},
	} {
		if !good.Valid() {
			t.Fatalf("expected valid: %+v", good)
		}
	}
	for _, bad := range []SerialSettings{
		{Mode: ""},
		{Mode: "bogus"},
		{Mode: "off", TurboBaud: true},
		{Mode: "off", ListenPort: 2323},
		{Mode: "modem", Remote: "127.0.0.1:2323"},
		{Mode: "tcp_client"},
		{Mode: "tcp_client", Remote: "127.0.0.1"},
		{Mode: "tcp_client", Remote: "127.0.0.1:0"},
		{Mode: "tcp_client", Remote: "127.0.0.1:2323", ListenPort: 2324},
		{Mode: "tcp_listen"},
		{Mode: "tcp_listen", ListenPort: 2323, Remote: "127.0.0.1:2323"},
	} {
		if bad.Valid() {
			t.Fatalf("expected invalid: %+v", bad)
		}
	}
}

func TestLibraryMachineSerialHeaders(t *testing.T) {
	t.Parallel()
	b := LibraryMachineBinding{
		GameID: "doom",
		Serial: &SerialSettings{Mode: "modem", ListenPort: 2323, TurboBaud: true},
	}
	if !b.Valid() {
		t.Fatal("valid serial binding rejected")
	}
	h := http.Header{}
	b.SetHeaders(h)
	got, ok := LibraryMachineHeaders(h)
	if !ok || got == nil || got.Serial == nil || *got.Serial != *b.Serial {
		t.Fatalf("roundtrip mismatch: got=%+v ok=%v", got, ok)
	}

	bClient := LibraryMachineBinding{
		GameID: "quake",
		Serial: &SerialSettings{Mode: "tcp_client", Remote: "10.0.0.2:2323"},
	}
	h = http.Header{}
	bClient.SetHeaders(h)
	got, ok = LibraryMachineHeaders(h)
	if !ok || got == nil || got.Serial == nil || *got.Serial != *bClient.Serial {
		t.Fatalf("tcp_client roundtrip mismatch: got=%+v ok=%v", got, ok)
	}

	h = http.Header{}
	h.Set(SerialModeHeader, "modem")
	if _, ok := LibraryMachineHeaders(h); ok {
		t.Fatal("serial header without game id accepted")
	}

	h = http.Header{}
	h.Set(LibraryGameHeader, "doom")
	h.Set(SerialModeHeader, "tcp_client")
	if _, ok := LibraryMachineHeaders(h); ok {
		t.Fatal("invalid tcp_client header accepted")
	}

	h = http.Header{}
	h.Set(LibraryGameHeader, "doom")
	h.Set(SerialModeHeader, "modem")
	h.Set(SerialTurboBaudHeader, "yes")
	if _, ok := LibraryMachineHeaders(h); ok {
		t.Fatal("invalid turbo_baud header accepted")
	}

	desc := corepackage.Descriptor{
		Interfaces: []corepackage.Interface{{ID: Pc386SerialInterfaceID, Major: 1, Minor: 0, Required: false}},
	}
	if !DeclaresPc386Serial(desc) {
		t.Fatal("expected optional pc386 serial interface to match")
	}
	desc.Interfaces[0].Major = 2
	if DeclaresPc386Serial(desc) {
		t.Fatal("expected major 2 serial interface not to match")
	}
}
