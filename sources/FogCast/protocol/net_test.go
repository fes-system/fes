package protocol

import (
	"net/http"
	"testing"

	"github.com/fes-system/fes/sources/software/corepackage"
)

func TestNetSettingsValidationAndHeaders(t *testing.T) {
	cases := []struct {
		name    string
		in      NetSettings
		wantErr bool
		want    NetSettings
	}{
		{"default off", NetSettings{}, false, NetSettings{Mode: "off"}},
		{"explicit off", NetSettings{Mode: "off"}, false, NetSettings{Mode: "off"}},
		{"nat with mac", NetSettings{Mode: "nat", Mac: "02:FE:53:11:22:33"}, false, NetSettings{Mode: "nat", Mac: "02:fe:53:11:22:33"}},
		{"ipx client", NetSettings{Mode: "ipx_client", Remote: "127.0.0.1:213"}, false, NetSettings{Mode: "ipx_client", Remote: "127.0.0.1:213"}},
		{"ipx server", NetSettings{Mode: "ipx_server", ListenPort: 2130}, false, NetSettings{Mode: "ipx_server", ListenPort: 2130}},
		{"udp_l2", NetSettings{Mode: "udp_l2", ListenPort: 3000, Remote: "127.0.0.1:3001"}, false, NetSettings{Mode: "udp_l2", ListenPort: 3000, Remote: "127.0.0.1:3001"}},
		{"bad mode", NetSettings{Mode: "slip"}, true, NetSettings{}},
		{"off with mac", NetSettings{Mode: "off", Mac: "02:fe:53:00:00:01"}, true, NetSettings{}},
		{"multicast mac", NetSettings{Mode: "nat", Mac: "01:02:03:04:05:06"}, true, NetSettings{}},
		{"zero mac", NetSettings{Mode: "nat", Mac: "00:00:00:00:00:00"}, true, NetSettings{}},
		{"nat with port", NetSettings{Mode: "nat", ListenPort: 213}, true, NetSettings{}},
		{"ipx client no remote", NetSettings{Mode: "ipx_client"}, true, NetSettings{}},
		{"ipx server zero port", NetSettings{Mode: "ipx_server"}, true, NetSettings{}},
		{"udp_l2 missing remote", NetSettings{Mode: "udp_l2", ListenPort: 3000}, true, NetSettings{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.in.Normalized()
			if (err != nil) != tc.wantErr {
				t.Fatalf("Normalized() err=%v, wantErr=%v", err, tc.wantErr)
			}
			if !tc.wantErr && got != tc.want {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
		})
	}

	h := http.Header{}
	in := &NetSettings{Mode: "ipx_client", Remote: "192.168.1.5:213", Mac: "02:fe:53:aa:bb:cc"}
	setNetHeaders(h, in)
	if !hasNetHeaders(h) {
		t.Fatal("expected net headers")
	}
	parsed, ok := parseNetHeaders(h)
	if !ok || parsed == nil || *parsed != *in {
		t.Fatalf("parseNetHeaders got (%+v, %v), want (%+v, true)", parsed, ok, *in)
	}
	if !DeclaresPc386Net(corepackage.Descriptor{Interfaces: []corepackage.Interface{{ID: Pc386NetInterfaceID, Major: 1, Minor: 0}}}) {
		t.Fatal("expected DeclaresPc386Net true")
	}
	if DeclaresPc386Net(corepackage.Descriptor{}) {
		t.Fatal("expected DeclaresPc386Net false")
	}
}
