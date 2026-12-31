// SPDX-License-Identifier: GPL-3.0-or-later

package agentapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/targetclient"
)

func TestPc386NetHeadersRoundTrip(t *testing.T) {
	ctx := context.Background()
	stub, pkgID, _ := newLibraryPersistenceTestStub()
	pc386CoreID := "fes.pc386"
	stub.activeStatus.ObservedCore = &pc386CoreID
	stub.activeStatus.CorePackage.CoreID = pc386CoreID
	stub.activeStatus.CorePackage.ABI = protocol.RuntimeContract{ID: "fes.computer", Major: 1, Minor: 1}

	srv := httptest.NewServer(newDevMux(http.NotFoundHandler(), stub, stub, nil, false, "secret", false, 0))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	client := targetclient.NewClient(u, "secret", srv.Client())

	cases := []protocol.NetSettings{
		{Mode: "off"},
		{Mode: "nat", Mac: "02:fe:53:12:34:56"},
		{Mode: "ipx_client", Remote: "192.168.1.50:2130"},
		{Mode: "ipx_server", ListenPort: 2130},
		{Mode: "udp_l2", Remote: "10.0.0.9:4001", ListenPort: 4000, Mac: "02:fe:53:aa:bb:cc"},
	}
	for _, tc := range cases {
		netCfg := tc
		if _, err := client.LoadLibraryMachineCore(ctx, 5, strings.NewReader("fcore"), pkgID, protocol.LibraryMachineBinding{
			GameID: "doom-net",
			Net:    &netCfg,
		}); err != nil {
			t.Fatalf("LoadLibraryMachineCore(%+v): %v", tc, err)
		}
		if stub.lastMachine.Net == nil || *stub.lastMachine.Net != tc {
			t.Fatalf("Net headers mismatch: got %+v want %+v", stub.lastMachine.Net, tc)
		}
	}
}
