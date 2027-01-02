package misterruntime

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
)

const fixturePackageID = "b131f98291e946c63d94a4b73f13f7ef9efe1bafda9f96ae1a13a2bff5f2a2f0"

func fixtureLines(t *testing.T, name string) []string {
	t.Helper()
	file, err := os.Open(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	var lines []string
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 1024), MaximumLineBytes)
	for scanner.Scan() {
		lines = append(lines, scanner.Text())
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	return lines
}

// currentDE25Fixture derives a current-envelope test response from a retained
// historical capture. The recorded file itself predates runtime_instance and
// remains unchanged; this is not a new DE25 hardware or producer capture.
func currentDE25Fixture(t *testing.T, line string) string {
	t.Helper()
	const key = `"active_package":`
	if strings.Contains(line, `"runtime_instance":`) || !strings.Contains(line, key) {
		t.Fatal("unexpected historical DE25 fixture envelope")
	}
	return strings.Replace(line, key, `"runtime_instance":"1234567890abcdef1234567890abcdef",`+key, 1)
}

func TestHistoricalDE25FixturesRequireRuntimeInstance(t *testing.T) {
	for _, name := range []string{"protocol-v2-de25-idle.jsonl", "protocol-v2-de25-recovered-menu-inspection.jsonl", "protocol-v2-de25-computer.jsonl", "protocol-v2-de25-standard-computer.jsonl"} {
		t.Run(name, func(t *testing.T) {
			line := fixtureLines(t, name)[0]
			if _, err := decodeProtocol2Response([]byte(line)); !errors.Is(err, errInvalidRuntimeResponse) {
				t.Fatalf("historical envelope accepted without runtime identity: %v", err)
			}
			if _, err := decodeProtocol2Response([]byte(currentDE25Fixture(t, line))); err != nil {
				t.Fatalf("derived current envelope rejected: %v", err)
			}
		})
	}
}

func TestProtocol2DE25ProducerIdleStatus(t *testing.T) {
	// Captured from NativeHardware's DE25 MENU fixture with the production C++
	// serializer, using FES_TEST_DE25_PROTOCOL_STATUS_RECORD. The test derives
	// the newer envelope while retaining the captured capabilities unchanged.
	lines := fixtureLines(t, "protocol-v2-de25-idle.jsonl")
	if len(lines) != 1 {
		t.Fatalf("producer responses=%d, want one idle response", len(lines))
	}
	server := newSequenceSocketFixture(t, []string{currentDE25Fixture(t, lines[0]) + "\n"})
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	response, err := NewClient(server.path).Protocol2Status(ctx)
	if err != nil || !validIdle(response) {
		t.Fatalf("DE25 producer idle was refused: response=%+v error=%v", response, err)
	}
	if response.MenuDisplay == nil || !response.MenuDisplay.Available || !response.MenuDisplay.FrameMapping || len(response.Capabilities.ABIs) != 2 {
		t.Fatalf("not the allocated DE25 MENU producer: %+v", response)
	}
	requests := server.wait(t)
	if len(requests) != 1 || strings.TrimSpace(requests[0]) != `{"protocol":2,"operation":"status"}` {
		t.Fatalf("status requests=%q", requests)
	}
}

func TestProtocol2DE25InspectionRetainsPreviousMenuFault(t *testing.T) {
	// Native TRWU8J8G, producer edfae407e: generation 3's MENU underflow
	// was recovered by generation 4 before this successful inspect_core.
	lines := fixtureLines(t, "protocol-v2-de25-recovered-menu-inspection.jsonl")
	if len(lines) != 1 {
		t.Fatal("expected one native inspection reply")
	}
	fixture := newSequenceSocketFixture(t, []string{currentDE25Fixture(t, lines[0]) + "\n"})
	response, err := NewClient(fixture.path).InspectCore(context.Background(), "/tmp/package",
		"3da0f1dfe2c71520a6953c544d9107131a2d6ec6187882bc633992dfa2751776")
	if err != nil || !response.OK || response.InspectedPackage == nil || !response.InspectedPackage.Compatible {
		t.Fatalf("native inspection result=%+v err=%v", response, err)
	}
	if response.Error == nil || response.Error.Code != "io_failed" || response.Error.Phase != "menu" ||
		response.State != "idle" || response.MenuDisplay == nil || !response.MenuDisplay.Available ||
		response.MenuDisplay.Generation != 4 || response.MenuDisplay.Underflows != 0 || response.MenuDisplay.Error != nil {
		t.Fatalf("lost retained fault or recovered MENU state: %+v", response)
	}
	fixture.wait(t)
}

func TestProtocol2DE25ProducerComputerStatus(t *testing.T) {
	// Derived from a production daemon response after native catalog loading.
	// Rejecting its declared profile stranded agent cleanup.
	lines := fixtureLines(t, "protocol-v2-de25-computer.jsonl")
	if len(lines) != 1 {
		t.Fatalf("producer responses=%d, want one active response", len(lines))
	}
	server := newSequenceSocketFixture(t, []string{currentDE25Fixture(t, lines[0]) + "\n"})
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	response, err := NewClient(server.path).Protocol2Status(ctx)
	if err != nil || response.State != "running_development" || response.ActivePackage == nil {
		t.Fatalf("DE25 active producer was refused: response=%+v error=%v", response, err)
	}
	active := response.ActivePackage
	if active.Descriptor.Target.ProgrammingProfile != "de25-hps-first-v1" || active.Observed.BuildID == nil || *active.Observed.BuildID != active.Descriptor.Build.ID {
		t.Fatalf("not the selected DE25 computer: %+v", active)
	}
	status := computerMediaStatus(response)
	binding := protocol.MediaUnitBinding{PackageID: active.PackageID, Generation: *response.Generation, Unit: 0}
	if !binding.AcceptsSize(status, 16375) || binding.AcceptsSize(status, 16376) {
		t.Fatalf("native DE25 media limit was lost during agent status conversion: %+v", status)
	}
	server.wait(t)
}

func TestProtocol2DE25StandardComputerProfileAndTapeLimit(t *testing.T) {
	// Derived from the C++ production-profile serializer with injected allocation
	// and atomic-register lifecycle after standard Start. This is a software
	// fixture, not a physical standard-core boot.
	line := currentDE25Fixture(t, fixtureLines(t, "protocol-v2-de25-standard-computer.jsonl")[0])
	server := newSequenceSocketFixture(t, []string{line + "\n"})
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	response, err := NewClient(server.path).Protocol2Status(ctx)
	if err != nil || response.ActivePackage == nil {
		t.Fatalf("standard profile refused: %v", err)
	}
	active := response.ActivePackage
	status := computerMediaStatus(response)
	if response.MenuDisplay == nil || !response.MenuDisplay.Session || !response.MenuDisplay.FrameMapping || response.MenuDisplay.Available {
		t.Fatalf("allocated session mapping agreement lost: %+v", response.MenuDisplay)
	}
	binding := protocol.MediaUnitBinding{PackageID: active.PackageID, Generation: *response.Generation, Unit: 0}
	if !binding.AcceptsSize(status, 16375) || binding.AcceptsSize(status, 16376) {
		t.Fatal("standard tape limit differs")
	}
	server.wait(t)
	for _, limit := range []string{`"max_bytes":16384`, `"max_bytes":16376`} {
		bad := strings.Replace(line, `"max_bytes":16375`, limit, 1)
		if _, err := decodeProtocol2Response([]byte(bad)); !errors.Is(err, errInvalidRuntimeResponse) {
			t.Fatalf("over-cap standard tape limit %s accepted: %v", limit, err)
		}
	}
}

func TestProtocol2DE25ActiveStatusRefusesChangedIdentity(t *testing.T) {
	line := currentDE25Fixture(t, fixtureLines(t, "protocol-v2-de25-computer.jsonl")[0])
	for name, raw := range map[string]string{
		"foreign profile":        strings.ReplaceAll(line, "de25-hps-first-v1", "unknown-profile"),
		"crossed board":          strings.ReplaceAll(line, "de25_nano", "de10_nano"),
		"other board tape limit": strings.Replace(line, `"max_bytes":16375`, `"max_bytes":16384`, 1),
		"unobserved identity":    strings.Replace(line, `"observed":{"abi":{"id":"fes.computer","major":1,"minor":0},"build_id":"a689d5a85cfe5b44c1c96501958f6516"}`, `"observed":{"abi":null,"build_id":null}`, 1),
	} {
		t.Run(name, func(t *testing.T) {
			if raw == line {
				t.Fatal("negative control did not change the producer response")
			}
			if _, err := decodeProtocol2Response([]byte(raw)); !errors.Is(err, errInvalidRuntimeResponse) {
				t.Fatalf("changed DE25 identity was accepted: %v", err)
			}
		})
	}
}

func TestProtocol2DecoderConsumesFrozenRuntimeFixturesExactly(t *testing.T) {
	lines := fixtureLines(t, "protocol-v2.jsonl")
	for index := 1; index < len(lines); index += 2 {
		if _, err := decodeProtocol2Response([]byte(lines[index])); err != nil {
			t.Fatalf("protocol-v2 line %d: %v", index+1, err)
		}
	}
	edges := fixtureLines(t, "protocol-v2-edge-responses.jsonl")
	for index, line := range edges {
		if _, err := decodeProtocol2Response([]byte(line)); err != nil {
			t.Fatalf("edge line %d: %v", index+1, err)
		}
	}
	maximum, err := decodeProtocol2Response([]byte(edges[len(edges)-1]))
	if err != nil || maximum.Generation == nil || *maximum.Generation != ^uint64(0) {
		t.Fatalf("maximum generation lost precision: %#v, %v", maximum.Generation, err)
	}
	for index, line := range fixtureLines(t, "protocol-v1-responses.jsonl") {
		if _, err := decodeProtocol2Response([]byte(line)); err == nil {
			t.Fatalf("retired protocol-v1 line %d accepted: %v", index+1, err)
		}
	}
}

func TestProtocol2DecoderRejectsClosedShapeAndSemanticViolations(t *testing.T) {
	valid := fixtureLines(t, "protocol-v2.jsonl")[1]
	inspection := fixtureLines(t, "protocol-v2.jsonl")[3]
	cases := map[string]string{
		"unknown field":                  strings.Replace(valid, `"inspected_package":null`, `"inspected_package":null,"extra":0`, 1),
		"duplicate field":                strings.Replace(valid, `"version":"fixture"`, `"version":"fixture","version":"again"`, 1),
		"missing field":                  strings.Replace(valid, `,"inspected_package":null`, ``, 1),
		"generation zero":                strings.Replace(valid, `"generation":null`, `"generation":0`, 1),
		"unsorted profiles":              strings.Replace(valid, `"development-contained-v1","fes-gp-v1"`, `"fes-gp-v1","development-contained-v1"`, 1),
		"duplicate ABI":                  strings.Replace(valid, `],"active_interfaces":[]`, `,{"id":"fes.simple-game","major":1,"minor":0,"interfaces":[]}],"active_interfaces":[]`, 1),
		"unknown phase":                  strings.Replace(valid, `"error":null`, `"error":{"code":"io_failed","message":"failed","phase":"other"}`, 1),
		"null interface array":           strings.Replace(valid, `"active_interfaces":[]`, `"active_interfaces":null`, 1),
		"null ABI minor":                 strings.Replace(valid, `"minor":0,"interfaces"`, `"minor":null,"interfaces"`, 1),
		"null description":               strings.Replace(inspection, `"description":"Synthetic test-only core bundle fixture; never deploy."`, `"description":null`, 1),
		"null required":                  strings.Replace(inspection, `"required":true`, `"required":null`, 1),
		"explicit empty optional system": strings.Replace(valid, `"system":null`, `"system":""`, 1),
	}
	for name, line := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := decodeProtocol2Response([]byte(line)); !errors.Is(err, errInvalidRuntimeResponse) {
				t.Fatalf("error = %v", err)
			}
		})
	}
}

// A package's [source] comes back from the runtime inside its descriptor.
func TestProtocol2DecoderAcceptsTheDescriptorSource(t *testing.T) {
	inspection := fixtureLines(t, "protocol-v2.jsonl")[3]
	if !strings.Contains(inspection, `"toolchain":"synthetic fixture generator 1.0 (test-only)"}}`) {
		t.Fatal("fixture descriptor no longer ends with its build")
	}
	with := func(source string) string {
		return strings.Replace(inspection, `"toolchain":"synthetic fixture generator 1.0 (test-only)"}}`,
			`"toolchain":"synthetic fixture generator 1.0 (test-only)"},"source":`+source+`}`, 1)
	}
	revision := strings.Repeat("3", 40)
	port := `{"license":"GPL-2.0-or-later","repository":"https://example.invalid/port","revision":"` + revision +
		`","upstream_repository":"https://example.invalid/upstream","upstream_revision":"` + strings.Repeat("4", 40) +
		`","notice":"Source: port\nCopyright"}`
	native := `{"license":"MIT","repository":"https://example.invalid/core","revision":"` + revision + `","notice":"n"}`
	for name, line := range map[string]string{"port": with(port), "native": with(native)} {
		response, err := decodeProtocol2Response([]byte(line))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if response.InspectedPackage == nil || response.InspectedPackage.Descriptor.Source == nil ||
			response.InspectedPackage.Descriptor.Source.Revision != revision {
			t.Fatalf("%s: source lost: %#v", name, response.InspectedPackage)
		}
	}
	for name, source := range map[string]string{
		"extra field":    strings.Replace(native, `"notice":"n"`, `"notice":"n","extra":0`, 1),
		"missing notice": strings.Replace(native, `,"notice":"n"`, ``, 1),
		"number licence": strings.Replace(native, `"license":"MIT"`, `"license":1`, 1),
		"not an object":  `"MIT"`,
	} {
		if _, err := decodeProtocol2Response([]byte(with(source))); err == nil {
			t.Fatalf("%s accepted", name)
		}
	}
}

func TestProtocol2ErrorAcceptsMediaDataPhase(t *testing.T) {
	if !validProtocol2Error(Protocol2Error{Code: "corrupt_data", Message: "bad ATA chunk", Phase: "media_data"}) {
		t.Fatal("rejected media_data error phase")
	}
}

func TestLoadCoreNegotiatesReadOnlyThenMutatesExactlyOnce(t *testing.T) {
	lines := fixtureLines(t, "protocol-v2.jsonl")
	fixture := newSequenceSocketFixture(t, []string{lines[1] + "\n", lines[5] + "\n"})
	response, err := NewClient(fixture.path).LoadCore(context.Background(),
		"/tmp/fogcast-development/core-packages/fixture", fixturePackageID)
	if err != nil {
		t.Fatal(err)
	}
	if !response.OK || response.ActivePackage == nil || response.Generation == nil ||
		response.ActivePackage.PackageID != fixturePackageID || *response.Generation != 1 {
		t.Fatalf("response = %#v", response)
	}
	requests := fixture.wait(t)
	want := []string{
		`{"protocol":2,"operation":"status"}`,
		`{"protocol":2,"operation":"load_core","package_path":"/tmp/fogcast-development/core-packages/fixture","package_id":"` + fixturePackageID + `"}`,
	}
	if fmt.Sprint(requests) != fmt.Sprint(want) {
		t.Fatalf("requests = %q", requests)
	}
}

func TestLoadCoreRejectsRetiredProtocolWithoutMutation(t *testing.T) {
	unsupported := `{"protocol":1,"ok":false,"state":"idle","execution":"none","system":null,"core":null,"error":{"code":"unsupported_protocol","message":"unsupported protocol"},"version":"old"}` + "\n"
	fixture := newSequenceSocketFixture(t, []string{unsupported})
	_, err := NewClient(fixture.path).LoadCore(context.Background(),
		"/tmp/fogcast-development/core-packages/fixture", fixturePackageID)
	if err == nil {
		t.Fatalf("error = %v", err)
	}
	if got := fixture.wait(t); len(got) != 1 || got[0] != `{"protocol":2,"operation":"status"}` {
		t.Fatalf("requests = %q", got)
	}
}

func TestLoadCoreNeverRetriesMalformedOrFailedMutation(t *testing.T) {
	t.Run("malformed negotiation", func(t *testing.T) {
		fixture := newSequenceSocketFixture(t, []string{"{}\n"})
		_, err := NewClient(fixture.path).LoadCore(context.Background(),
			"/tmp/fogcast-development/core-packages/fixture", fixturePackageID)
		if !errors.Is(err, errInvalidRuntimeResponse) {
			t.Fatalf("error = %v", err)
		}
		if got := fixture.wait(t); len(got) != 1 {
			t.Fatalf("requests = %q", got)
		}
	})
	t.Run("failed mutation", func(t *testing.T) {
		status := fixtureLines(t, "protocol-v2.jsonl")[1]
		failed := fixtureLines(t, "protocol-v2-edge-responses.jsonl")[2]
		fixture := newSequenceSocketFixture(t, []string{status + "\n", failed + "\n"})
		response, err := NewClient(fixture.path).LoadCore(context.Background(),
			"/tmp/fogcast-development/core-packages/fixture", fixturePackageID)
		if err != nil || response.OK || response.Error == nil || response.Error.Phase != "admission" {
			t.Fatalf("response=%#v err=%v", response, err)
		}
		if got := fixture.wait(t); len(got) != 2 {
			t.Fatalf("requests = %q", got)
		}
	})
	t.Run("unavailable", func(t *testing.T) {
		client := NewClient(filepath.Join(t.TempDir(), "missing.sock"))
		_, err := client.LoadCore(context.Background(),
			"/tmp/fogcast-development/core-packages/fixture", fixturePackageID)
		if !errors.Is(err, errRuntimeConnection) {
			t.Fatalf("error = %v", err)
		}
	})
}

func TestLoadCoreReportsTheExactRequestWriteBoundary(t *testing.T) {
	t.Run("cancelled before negotiation", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err := NewClient(filepath.Join(t.TempDir(), "missing.sock")).LoadCore(ctx,
			"/tmp/package", fixturePackageID)
		if err == nil || protocol2MutationAttempted(err) {
			t.Fatalf("attempted=%t error=%v", protocol2MutationAttempted(err), err)
		}
	})
	t.Run("connection failed before negotiation", func(t *testing.T) {
		_, err := NewClient(filepath.Join(t.TempDir(), "missing.sock")).LoadCore(context.Background(),
			"/tmp/package", fixturePackageID)
		if err == nil || protocol2MutationAttempted(err) {
			t.Fatalf("attempted=%t error=%v", protocol2MutationAttempted(err), err)
		}
	})
	t.Run("connection failed before mutation write", func(t *testing.T) {
		status := fixtureLines(t, "protocol-v2.jsonl")[1]
		fixture := newNegotiationOnlySocketFixture(t, status+"\n")
		_, err := NewClient(fixture.path).LoadCore(context.Background(), "/tmp/package", fixturePackageID)
		if !errors.Is(err, errRuntimeConnection) || protocol2MutationAttempted(err) {
			t.Fatalf("attempted=%t error=%v", protocol2MutationAttempted(err), err)
		}
		if got := fixture.wait(t); len(got) != 1 || got[0] != `{"protocol":2,"operation":"status"}` {
			t.Fatalf("requests = %q", got)
		}
	})
	t.Run("response lost after mutation write", func(t *testing.T) {
		status := fixtureLines(t, "protocol-v2.jsonl")[1]
		fixture := newSequenceSocketFixture(t, []string{status + "\n", ""})
		_, err := NewClient(fixture.path).LoadCore(context.Background(), "/tmp/package", fixturePackageID)
		if err == nil || !protocol2MutationAttempted(err) {
			t.Fatalf("attempted=%t error=%v", protocol2MutationAttempted(err), err)
		}
		fixture.wait(t)
	})
}

func TestProtocol2MutationRequiresTheCompleteNewlineTerminatedFrame(t *testing.T) {
	frame := []byte("{\"protocol\":2}\n")
	if protocol2FrameDispatched(len(frame)-1, len(frame)) {
		t.Fatal("short write before final newline was classified as dispatched")
	}
	if !protocol2FrameDispatched(len(frame), len(frame)) {
		t.Fatal("complete newline-terminated frame was not classified as dispatched")
	}
}

func TestProtocol2OperationsRejectAnotherOperationsInspectionEnvelope(t *testing.T) {
	lines := fixtureLines(t, "protocol-v2.jsonl")
	t.Run("status", func(t *testing.T) {
		fixture := newSequenceSocketFixture(t, []string{lines[3] + "\n"})
		_, err := NewClient(fixture.path).Protocol2Status(context.Background())
		if !errors.Is(err, errInvalidRuntimeResponse) {
			t.Fatalf("error = %v", err)
		}
		fixture.wait(t)
	})
	t.Run("load", func(t *testing.T) {
		fixture := newSequenceSocketFixture(t, []string{lines[1] + "\n", lines[3] + "\n"})
		_, err := NewClient(fixture.path).LoadCore(context.Background(),
			"/tmp/fogcast-development/core-packages/fixture", fixturePackageID)
		if !errors.Is(err, errInvalidRuntimeResponse) {
			t.Fatalf("error = %v", err)
		}
		fixture.wait(t)
	})
	t.Run("inspect", func(t *testing.T) {
		fixture := newSequenceSocketFixture(t, []string{lines[1] + "\n"})
		_, err := NewClient(fixture.path).InspectCore(context.Background(),
			"/tmp/fogcast-development/core-packages/fixture", fixturePackageID)
		if !errors.Is(err, errInvalidRuntimeResponse) {
			t.Fatalf("error = %v", err)
		}
		fixture.wait(t)
	})
}

func TestProtocol2StatusRequiresASuccessfulReadOnlyReply(t *testing.T) {
	failed := fixtureLines(t, "protocol-v2-edge-responses.jsonl")[1]
	fixture := newSequenceSocketFixture(t, []string{failed + "\n"})
	_, err := NewClient(fixture.path).Protocol2Status(context.Background())
	if !errors.Is(err, errInvalidRuntimeResponse) {
		t.Fatalf("error = %v", err)
	}
	fixture.wait(t)
}

func TestProtocol2StatusAcceptsMenuDisplayEvidenceForIdle(t *testing.T) {
	valid := fixtureLines(t, "protocol-v2.jsonl")[1]
	menu := `,"menu_display":{"available":false,"package_id":"` + strings.Repeat("a", 64) + `","generation":0,"width":1280,"height":720,"stride":5120,"byte_count":3686400,"slot_bytes":4194304,"slots":2,"format":"bgrx8888","displayed_sequence":0,"underflows":0,"error":{"code":"io_failed","message":"open fes-window: No such file or directory","phase":"menu_window"}}`
	withMenu := strings.Replace(valid, `"inspected_package":null`, `"inspected_package":null`+menu, 1)
	fixture := newSequenceSocketFixture(t, []string{withMenu + "\n"})
	status, err := NewClient(fixture.path).Protocol2Status(context.Background())
	if err != nil || !validIdle(status) {
		t.Fatalf("menu status rejected as idle: %#v, %v", status, err)
	}
	fixture.wait(t)
	malformed := strings.Replace(withMenu, `"format":"bgrx8888"`, `"format":"bgrx8888","surprise":true`, 1)
	if _, err := decodeProtocol2Response([]byte(malformed)); !errors.Is(err, errInvalidRuntimeResponse) {
		t.Fatalf("unknown menu evidence accepted: %v", err)
	}
	for _, value := range []string{"true", "false"} {
		framed := strings.Replace(withMenu, `"available":false`, `"available":false,"frame_mapping":`+value, 1)
		decoded, err := decodeProtocol2Response([]byte(framed))
		if err != nil || decoded.MenuDisplay == nil || decoded.MenuDisplay.FrameMapping != (value == "true") {
			t.Fatalf("mapping lifetime lost: %#v, %v", decoded.MenuDisplay, err)
		}
	}
	for _, value := range []string{`null`, `1`, `"true"`, `{}`} {
		framed := strings.Replace(withMenu, `"available":false`, `"available":false,"frame_mapping":`+value, 1)
		if _, err := decodeProtocol2Response([]byte(framed)); !errors.Is(err, errInvalidRuntimeResponse) {
			t.Fatalf("nonboolean mapping lifetime accepted: %s, %v", value, err)
		}
	}
	// The idle display's live re-read: optional, and with the transmitter
	// reads carried as their own all-or-nothing object.
	display := `,"live":{"enabled":true,"faulted":false,"quiesced":false,"displayed_sequence":4,"underflows_total":7,"recovery_abandoned":false}`
	link := `,"live":{"enabled":true,"faulted":false,"quiesced":false,"displayed_sequence":4,"underflows_total":7,"recovery_abandoned":true,"transmitter":{"hot_plug":true,"rx_sense":true,"pll_lock":true,"vic":4}}`
	for _, live := range []string{display, link} {
		carried := strings.Replace(withMenu, `"underflows":0,"error"`, `"underflows":0`+live+`,"error"`, 1)
		decoded, err := decodeProtocol2Response([]byte(carried))
		if err != nil || decoded.MenuDisplay == nil || decoded.MenuDisplay.Live == nil ||
			!decoded.MenuDisplay.Live.Enabled || decoded.MenuDisplay.Live.DisplayedSequence != 4 {
			t.Fatalf("live display evidence lost: %#v, %v", decoded.MenuDisplay, err)
		}
		// The absolute counter is its own member: the per-present delta's
		// one-scanline cap says nothing about it.
		if decoded.MenuDisplay.Live.UnderflowsTotal != 7 || decoded.MenuDisplay.Underflows != 0 {
			t.Fatalf("live counter confused with the present delta: %#v", decoded.MenuDisplay)
		}
		// Whether the runtime has stopped recovering this loss travels with
		// the sample: a client must not present to force recovery it withheld.
		if decoded.MenuDisplay.Live.RecoveryAbandoned != (live == link) {
			t.Fatalf("abandoned recovery lost: %#v", decoded.MenuDisplay.Live)
		}
		if (decoded.MenuDisplay.Live.Transmitter != nil) != (live == link) {
			t.Fatalf("transmitter reads mismatched their presence: %#v", decoded.MenuDisplay.Live)
		}
		if live == link && (!decoded.MenuDisplay.Live.Transmitter.PLLLock ||
			decoded.MenuDisplay.Live.Transmitter.VIC != 4) {
			t.Fatalf("transmitter reads lost: %#v", decoded.MenuDisplay.Live.Transmitter)
		}
		// Re-encoding a decoded response reproduces a response this same
		// decoder accepts: presence is all-or-nothing on both sides.
		encoded, err := json.Marshal(decoded)
		if err != nil {
			t.Fatalf("live display evidence does not re-encode: %v", err)
		}
		if _, err := decodeProtocol2Response(encoded); err != nil {
			t.Fatalf("re-encoded live display evidence rejected: %s, %v", encoded, err)
		}
	}
	// The runtime's verdict on whether scanout is showing the committed
	// frame, made where both numbers are read in one breath. The sampled
	// displayed_sequence beside it is a diagnostic, not the comparison. The
	// verdict is optional: the two samples above carry none, as a runtime
	// older than it does, and that must decode as "unsaid" rather than be
	// refused or read as a loss.
	for _, live := range []string{display, link} {
		carried := strings.Replace(withMenu, `"underflows":0,"error"`, `"underflows":0`+live+`,"error"`, 1)
		decoded, err := decodeProtocol2Response([]byte(carried))
		if err != nil || decoded.MenuDisplay == nil || decoded.MenuDisplay.Live == nil ||
			decoded.MenuDisplay.Live.ScanoutFrame != "" {
			t.Fatalf("an absent verdict was not decoded as unsaid: %#v, %v", decoded.MenuDisplay, err)
		}
	}
	for _, verdict := range []string{"unknown", "matching", "mismatched"} {
		live := `,"live":{"enabled":true,"faulted":false,"quiesced":false,"displayed_sequence":4,` +
			`"scanout_frame":"` + verdict + `","underflows_total":7,"recovery_abandoned":false}`
		carried := strings.Replace(withMenu, `"underflows":0,"error"`, `"underflows":0`+live+`,"error"`, 1)
		decoded, err := decodeProtocol2Response([]byte(carried))
		if err != nil || decoded.MenuDisplay == nil || decoded.MenuDisplay.Live == nil ||
			decoded.MenuDisplay.Live.ScanoutFrame != verdict {
			t.Fatalf("committed-frame verdict lost: %#v, %v", decoded.MenuDisplay, err)
		}
		encoded, err := json.Marshal(decoded)
		if err != nil {
			t.Fatalf("committed-frame verdict does not re-encode: %v", err)
		}
		if _, err := decodeProtocol2Response(encoded); err != nil {
			t.Fatalf("re-encoded committed-frame verdict rejected: %s, %v", encoded, err)
		}
	}
	for _, live := range []string{
		`,"live":{"enabled":true,"faulted":false,"quiesced":false,"displayed_sequence":4}`,
		`,"live":{"enabled":true,"faulted":false,"quiesced":false,"displayed_sequence":4,"underflows_total":0,"scanout_frame":true}`,
		`,"live":{"enabled":true,"faulted":false,"quiesced":false,"displayed_sequence":4,"underflows_total":0,"scanout_frame":2}`,
		`,"live":{"enabled":1,"faulted":false,"quiesced":false,"displayed_sequence":4,"underflows_total":0}`,
		`,"live":{"enabled":true,"faulted":false,"quiesced":false,"displayed_sequence":4,"underflows_total":0,"pll_lock":true}`,
		`,"live":{"enabled":true,"faulted":false,"quiesced":false,"displayed_sequence":4,"underflows_total":0,"transmitter":{"hot_plug":true,"rx_sense":true,"pll_lock":true}}`,
		`,"live":{"enabled":true,"faulted":false,"quiesced":false,"displayed_sequence":4,"underflows_total":0,"surprise":true}`,
	} {
		carried := strings.Replace(withMenu, `"underflows":0,"error"`, `"underflows":0`+live+`,"error"`, 1)
		if _, err := decodeProtocol2Response([]byte(carried)); !errors.Is(err, errInvalidRuntimeResponse) {
			t.Fatalf("malformed live display evidence accepted: %s, %v", live, err)
		}
	}
	// Clients draw into granted slots; the staging format and damage
	// capability of the copying runtime are no longer status fields.
	for _, stale := range []string{
		strings.Replace(withMenu, `"underflows":0`, `"underflows":0,"damage":true`, 1),
		strings.Replace(withMenu, `"slots":2,"format":"bgrx8888"`, `"staging_format":"rgba8888"`, 1),
		strings.Replace(withMenu, `"format":"bgrx8888"`, `"format":8888`, 1),
	} {
		if _, err := decodeProtocol2Response([]byte(stale)); !errors.Is(err, errInvalidRuntimeResponse) {
			t.Fatalf("stale menu shape accepted: %v", err)
		}
	}
}

func TestProtocol2StatusAcceptsPromotedMenuFailures(t *testing.T) {
	valid := fixtureLines(t, "protocol-v2.jsonl")[1]
	for _, phase := range []string{"menu", "menu_window"} {
		t.Run(phase, func(t *testing.T) {
			withError := strings.Replace(valid, `"error":null`, `"error":{"code":"io_failed","message":"menu scanout failed","phase":"`+phase+`"}`, 1)
			fixture := newSequenceSocketFixture(t, []string{withError + "\n"})
			status, err := NewClient(fixture.path).Protocol2Status(context.Background())
			if err != nil || !validIdle(status) {
				t.Fatalf("promoted %s error rejected: %#v, %v", phase, status, err)
			}
			fixture.wait(t)
		})
	}
}

func TestProtocol2PackageOperationsBindSuccessfulRepliesToRequestedIdentityAndState(t *testing.T) {
	lines := fixtureLines(t, "protocol-v2.jsonl")
	otherID := strings.Repeat("d", 64)
	t.Run("load mismatched package", func(t *testing.T) {
		mismatch := strings.Replace(lines[5], fixturePackageID, otherID, 1)
		fixture := newSequenceSocketFixture(t, []string{lines[1] + "\n", mismatch + "\n"})
		_, err := NewClient(fixture.path).LoadCore(context.Background(), "/tmp/package", fixturePackageID)
		if !errors.Is(err, errInvalidRuntimeResponse) {
			t.Fatalf("error=%v", err)
		}
		fixture.wait(t)
	})
	t.Run("load status shaped success", func(t *testing.T) {
		fixture := newSequenceSocketFixture(t, []string{lines[1] + "\n", lines[1] + "\n"})
		_, err := NewClient(fixture.path).LoadCore(context.Background(), "/tmp/package", fixturePackageID)
		if !errors.Is(err, errInvalidRuntimeResponse) {
			t.Fatalf("error=%v", err)
		}
		fixture.wait(t)
	})
	t.Run("inspect mismatched package", func(t *testing.T) {
		mismatch := strings.Replace(lines[3], fixturePackageID, otherID, 1)
		fixture := newSequenceSocketFixture(t, []string{mismatch + "\n"})
		_, err := NewClient(fixture.path).InspectCore(context.Background(), "/tmp/package", fixturePackageID)
		if !errors.Is(err, errInvalidRuntimeResponse) {
			t.Fatalf("error=%v", err)
		}
		fixture.wait(t)
	})
}

func TestProtocol2RejectsContradictoryCompatibilityAndActiveEvidence(t *testing.T) {
	lines := fixtureLines(t, "protocol-v2.jsonl")
	inspection := lines[3]
	active := strings.Replace(lines[5],
		`"active_interfaces":[{"id":"fes.gamepad","major":1,"minor":0}]`,
		`"active_interfaces":[{"id":"fes.gamepad","major":1,"minor":0},{"id":"fes.video.fixed-720p60","major":1,"minor":0}]`, 1)
	cases := map[string]string{
		"compatible profile absent": strings.Replace(inspection, `,"fes-gp-v1"`, ``, 1),
		"compatible ABI absent":     strings.Replace(inspection, `"id":"fes.simple-game"`, `"id":"vendor.other"`, 1),
		"compatible required interface absent": strings.Replace(inspection,
			`,{"id":"fes.video.fixed-720p60","major":1,"minor":0}`, ``, 1),
		"active interface not declared": strings.Replace(active,
			`{"id":"fes.gamepad","major":1,"minor":0}`, `{"id":"vendor.input","major":1,"minor":0}`, 1),
		"active interface intersection incomplete": strings.Replace(active,
			`,{"id":"fes.video.fixed-720p60","major":1,"minor":0}`, ``, 1),
	}
	for name, response := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := decodeProtocol2Response([]byte(response)); !errors.Is(err, errInvalidRuntimeResponse) {
				t.Fatalf("error=%v", err)
			}
		})
	}
}

func TestProtocol2CapabilitiesAllowDistinctVersionsOfOneABI(t *testing.T) {
	capabilities := Protocol2Capabilities{
		ProgrammingProfiles: []string{"fes-gp-v1"},
		ABIs: []Protocol2ABI{
			{ID: "fes.computer", Major: 1, Minor: 0},
			{ID: "fes.computer", Major: 1, Minor: 1},
		},
	}
	if !validCapabilities(capabilities) {
		t.Fatal("distinct advertised ABI versions were rejected")
	}
	capabilities.ABIs = append(capabilities.ABIs, capabilities.ABIs[1])
	if validCapabilities(capabilities) {
		t.Fatal("duplicate advertised ABI version was accepted")
	}
	capabilities.ABIs = []Protocol2ABI{
		{ID: "fes.computer", Major: 1, Minor: 1},
		{ID: "fes.computer", Major: 1, Minor: 0},
	}
	if validCapabilities(capabilities) {
		t.Fatal("out-of-order ABI versions were accepted")
	}
}

func TestProtocol2ActivePackageRequiresRegistryAndProfileObservationSemantics(t *testing.T) {
	lines := fixtureLines(t, "protocol-v2.jsonl")
	fes := lines[5]
	video := `,{"id":"fes.video.fixed-720p60","major":1,"minor":0}`
	cases := map[string]string{
		"required interface absent from ABI and active lists": strings.ReplaceAll(fes, video, ""),
		"fes gp observed identity absent": strings.Replace(fes,
			`"observed":{"abi":{"id":"fes.simple-game","major":1,"minor":0},"build_id":"0123456789abcdef0123456789abcdef"}`,
			`"observed":{"abi":null,"build_id":null}`, 1),
	}
	for name, response := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := decodeProtocol2Response([]byte(response)); !errors.Is(err, errInvalidRuntimeResponse) {
				t.Fatalf("error=%v", err)
			}
		})
	}
}

func TestProtocol2DescriptorUsesSharedPayloadIndependentValidation(t *testing.T) {
	inspection := fixtureLines(t, "protocol-v2.jsonl")[3]
	cases := map[string]string{
		"empty HTTPS authority":   strings.Replace(inspection, `https://example.invalid/fes-pong`, `https://`, 1),
		"credentialed repository": strings.Replace(inspection, `https://example.invalid/fes-pong`, `https://user@example.invalid/repo`, 1),
		"name control":            strings.Replace(inspection, `"name":"FES Pong"`, `"name":"FES\u0001Pong"`, 1),
		"toolchain control":       strings.Replace(inspection, `synthetic fixture generator 1.0 (test-only)`, `synthetic\u0001tool`, 1),
	}
	for name, response := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := decodeProtocol2Response([]byte(response)); !errors.Is(err, errInvalidRuntimeResponse) {
				t.Fatalf("error=%v", err)
			}
		})
	}
}

func TestProtocol2DescriptorRepositoryMatchesSharedSixteenCasePolicy(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "corepackage", "testdata", "repository-uri-cases.json"))
	if err != nil {
		t.Fatal(err)
	}
	var corpus struct {
		Cases []struct {
			Repository string `json:"repository"`
			Valid      bool   `json:"valid"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(data, &corpus); err != nil {
		t.Fatal(err)
	}
	inspection := fixtureLines(t, "protocol-v2.jsonl")[3]
	const original = "https://example.invalid/fes-pong"
	for _, testCase := range corpus.Cases {
		t.Run(testCase.Repository, func(t *testing.T) {
			response := strings.Replace(inspection, original, testCase.Repository, 1)
			_, err := decodeProtocol2Response([]byte(response))
			if (err == nil) != testCase.Valid {
				t.Fatalf("valid=%t error=%v", testCase.Valid, err)
			}
		})
	}
}

func TestLoadCoreRejectsInvalidIdentityAndPathBeforeNegotiation(t *testing.T) {
	client := NewClient(filepath.Join(t.TempDir(), "must-not-dial.sock"))
	for _, input := range []struct{ path, id string }{
		{"relative", fixturePackageID},
		{"/tmp/package", "ABC"},
		{"/tmp/../package", fixturePackageID},
	} {
		if _, err := client.LoadCore(context.Background(), input.path, input.id); !errors.Is(err, errInvalidRuntimeRequest) {
			t.Fatalf("LoadCore(%q,%q) error=%v", input.path, input.id, err)
		}
	}
}

func newNegotiationOnlySocketFixture(t *testing.T, response string) *sequenceSocketFixture {
	t.Helper()
	path := temporarySocketPath(t)
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	fixture := &sequenceSocketFixture{path: path, done: make(chan fixtureResult, 1)}
	go func() {
		connection, acceptErr := listener.Accept()
		result := fixtureResult{err: acceptErr}
		if acceptErr == nil {
			result.request, result.err = readNewline(connection)
			// Stop accepting mutation connections before publishing negotiation
			// success. The accepted status connection remains usable after Close.
			// Closing afterwards races the client's next dial and can legitimately
			// allow a complete mutation write before the reply is lost.
			closeErr := listener.Close()
			if result.err == nil {
				result.err = closeErr
			}
			if result.err == nil {
				_, result.err = writeAll(connection, response)
			}
			_ = connection.Close()
		}
		fixture.done <- result
	}()
	return fixture
}

type sequenceSocketFixture struct {
	path string
	done chan fixtureResult
}

func newSequenceSocketFixture(t *testing.T, responses []string) *sequenceSocketFixture {
	t.Helper()
	path := temporarySocketPath(t)
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	fixture := &sequenceSocketFixture{path: path, done: make(chan fixtureResult, len(responses))}
	go func() {
		defer listener.Close()
		for _, response := range responses {
			connection, acceptErr := listener.Accept()
			result := fixtureResult{err: acceptErr}
			if acceptErr == nil {
				result.request, result.err = readNewline(connection)
				if result.err == nil && response != "" {
					_, result.err = writeAll(connection, response)
				}
				if result.err == nil && response != "" {
					result.err = requireClientClose(connection)
				}
				_ = connection.Close()
			}
			fixture.done <- result
			if result.err != nil {
				return
			}
		}
	}()
	return fixture
}

func (fixture *sequenceSocketFixture) wait(t *testing.T) []string {
	t.Helper()
	var requests []string
	for cap(fixture.done) > len(requests) {
		select {
		case result := <-fixture.done:
			if result.err != nil {
				t.Fatal(result.err)
			}
			requests = append(requests, result.request)
		case <-time.After(time.Second):
			t.Fatal("sequence socket fixture did not finish")
		}
	}
	return requests
}

func TestROMDescriptorShapeRequiresClosedFormat3Table(t *testing.T) {
	var response map[string]json.RawMessage
	if err := json.Unmarshal([]byte(fixtureLines(t, "protocol-v2.jsonl")[3]), &response); err != nil {
		t.Fatal(err)
	}
	var inspection map[string]json.RawMessage
	if err := json.Unmarshal(response["inspected_package"], &inspection); err != nil {
		t.Fatal(err)
	}
	raw := strings.Replace(string(inspection["descriptor"]), `"format":2`, `"format":3,"rom":{"id":"machine","role":"firmware","source_size":8192,"file":"rom-map.json","size":100,"sha256":"`+strings.Repeat("a", 64)+`"}`, 1)
	if err := validateDescriptorShape([]byte(raw)); err != nil {
		t.Fatal(err)
	}
	for name, bad := range map[string]string{
		"wrong format": strings.Replace(raw, `"format":3`, `"format":2`, 1),
		"missing size": strings.Replace(raw, `"source_size":8192,`, "", 1),
		"null size":    strings.Replace(raw, `"source_size":8192`, `"source_size":null`, 1),
		"unknown key":  strings.Replace(raw, `"role":"firmware"`, `"role":"firmware","extra":1`, 1),
	} {
		t.Run(name, func(t *testing.T) {
			if err := validateDescriptorShape([]byte(bad)); err == nil {
				t.Fatal("invalid descriptor accepted")
			}
		})
	}
}

func TestProtocol2ConsumesRuntimeROMInspection(t *testing.T) {
	lines := fixtureLines(t, "protocol-v2-rom-package-responses.jsonl")
	if len(lines) != 2 {
		t.Fatal("expected inspection and running fixtures")
	}
	response, err := decodeProtocol2Response([]byte(lines[0]))
	if err != nil {
		t.Fatal(err)
	}
	inspection := response.InspectedPackage
	if !response.OK || inspection == nil || !inspection.Compatible || inspection.CompatibilityError != nil || response.Capabilities.ROMLinking != 1 || inspection.Descriptor.Format != 3 || inspection.Descriptor.ROM == nil {
		t.Fatalf("incorrect format3 inspection: %+v", inspection)
	}
	fixture := newSequenceSocketFixture(t, []string{lines[0] + "\n"})
	if _, err := NewClient(fixture.path).InspectCore(context.Background(), "/tmp/package", inspection.PackageID); err != nil {
		t.Fatal(err)
	}
	fixture.wait(t)
}

func TestProtocol2ROMLinkingCapabilityIsTyped(t *testing.T) {
	base := fixtureLines(t, "protocol-v2.jsonl")[1]
	advertised := strings.Replace(base, `"active_interfaces":[]`, `"active_interfaces":[],"rom_linking":1`, 1)
	if _, err := decodeProtocol2Response([]byte(advertised)); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{`null`, `"1"`, `true`, `1.0`} {
		malformed := strings.Replace(advertised, `"rom_linking":1`, `"rom_linking":`+bad, 1)
		if _, err := decodeProtocol2Response([]byte(malformed)); err == nil {
			t.Fatalf("invalid capability accepted: %s", bad)
		}
	}
}

// A MiSTer port runs behind the DE25 shell; the runtime proves the shell and
// reports no observed build, as it does for the DE10 MiSTer profiles.
func misterShellResponse(t *testing.T) Protocol2Response {
	t.Helper()
	r := computerResponse(t)
	active := r.ActivePackage
	active.Descriptor.Core.ID = "mister.template"
	active.Descriptor.Core.System = ""
	active.Descriptor.Target = corepackage.Target{Platform: "de25_nano", Device: "A5EB013BB23BE4SCS", ProgrammingProfile: "de25-mister-shell-v1"}
	active.Descriptor.ABI = corepackage.Contract{ID: "fes.mister-shell", Major: 1}
	active.Observed = Protocol2Observed{}
	active.Descriptor.Interfaces = []corepackage.Interface{
		{ID: "fes.video.fixed-720p60", Major: 1, Required: true}, {ID: "fes.audio.pcm-s16-stereo-48k", Major: 1, Required: true},
		{ID: "fes.video.session-display", Major: 1, Required: true}, {ID: "fes.fabric.video.display-plane", Major: 1, Required: true},
		{ID: "fes.fabric.de25-scanout", Major: 1, Minor: 3, Required: true},
	}
	supported := []Protocol2Interface{{ID: "fes.audio.pcm-s16-stereo-48k", Major: 1}, {ID: "fes.fabric.de25-scanout", Major: 1, Minor: 3},
		{ID: "fes.fabric.video.display-plane", Major: 1}, {ID: "fes.video.fixed-720p60", Major: 1}, {ID: "fes.video.session-display", Major: 1}}
	r.Capabilities.ABIs = []Protocol2ABI{{ID: "fes.mister-shell", Major: 1, Interfaces: supported}}
	r.Capabilities.ActiveInterfaces = append([]Protocol2Interface(nil), supported...)
	r.Capabilities.ProgrammingProfiles = []string{"de25-mister-shell-v1"}
	r.Capabilities.MediaUnits = nil
	core := "mister.template"
	r.Core = &core
	return r
}

func TestProtocol2AcceptsAMisterShellPort(t *testing.T) {
	r := misterShellResponse(t)
	if !validActivePackage(*r.ActivePackage, r.Capabilities) {
		t.Fatal("MiSTer shell port rejected")
	}
	if _, err := decodeProtocol2Response([]byte(responseLine(t, r))); err != nil {
		t.Fatalf("MiSTer shell status rejected: %v", err)
	}
	for name, mutate := range map[string]func(*Protocol2ActivePackage){
		"observed build": func(a *Protocol2ActivePackage) {
			id := strings.Repeat("0", 32)
			a.Observed = Protocol2Observed{ABI: &Protocol2Contract{ID: "fes.mister-shell", Major: 1}, BuildID: &id}
		},
		"DE10 target":   func(a *Protocol2ActivePackage) { a.Descriptor.Target.Platform = "de10_nano" },
		"computer ABI":  func(a *Protocol2ActivePackage) { a.Descriptor.ABI = corepackage.Contract{ID: "fes.computer", Major: 1} },
		"shell major 2": func(a *Protocol2ActivePackage) { a.Descriptor.ABI.Major = 2 },
	} {
		t.Run(name, func(t *testing.T) {
			bad := misterShellResponse(t)
			mutate(bad.ActivePackage)
			if validActivePackage(*bad.ActivePackage, bad.Capabilities) {
				t.Fatal("accepted")
			}
		})
	}
}

// A port that loads files declares the blob and its stream; the runtime
// offers both and reports the stream up to its own limit, a raw CD's at most.
func TestProtocol2AcceptsAMisterShellPortThatLoadsFiles(t *testing.T) {
	r := misterShellResponse(t)
	files := []corepackage.Interface{{ID: "fes.media.blob", Major: 1, Required: true}, {ID: "fes.media.blob-stream", Major: 1, Required: true}}
	r.ActivePackage.Descriptor.Interfaces = append(r.ActivePackage.Descriptor.Interfaces, files...)
	supported := []Protocol2Interface{{ID: "fes.audio.pcm-s16-stereo-48k", Major: 1}, {ID: "fes.fabric.de25-scanout", Major: 1, Minor: 3},
		{ID: "fes.fabric.video.display-plane", Major: 1}, {ID: "fes.media.blob", Major: 1}, {ID: "fes.media.blob-stream", Major: 1},
		{ID: "fes.video.fixed-720p60", Major: 1}, {ID: "fes.video.session-display", Major: 1}}
	r.Capabilities.ABIs = []Protocol2ABI{{ID: "fes.mister-shell", Major: 1, Interfaces: supported}}
	r.Capabilities.ActiveInterfaces = append([]Protocol2Interface(nil), supported...)
	r.Capabilities.MediaStream = &protocol.MediaStreamCapability{Interface: protocol.MediaStreamInterface(),
		MinBytes: 1, MaxBytes: uint32(protocol.MaxMediaStreamBytes), ChunkBytes: 512}
	if _, err := decodeProtocol2Response([]byte(responseLine(t, r))); err != nil {
		t.Fatalf("MiSTer shell port with files rejected: %v", err)
	}
	// The PSX core's bound disc raises the runtime's limit to a raw CD's.
	r.Capabilities.MediaStream.MaxBytes = uint32(protocol.PceCDMaxBytes)
	if _, err := decodeProtocol2Response([]byte(responseLine(t, r))); err != nil {
		t.Fatalf("MiSTer shell raw-disc limit rejected: %v", err)
	}
	r.Capabilities.MediaStream.MaxBytes++
	if _, err := decodeProtocol2Response([]byte(responseLine(t, r))); err == nil {
		t.Fatal("a stream past its limit was accepted")
	}
}

// A port may name one slot for each kind of file it takes, as ColecoVision
// does for its own cartridges and an SG-1000's. They share the one stream.
func TestProtocol2AcceptsAMisterShellPortWithTwoSlots(t *testing.T) {
	r := misterShellResponse(t)
	d := &r.ActivePackage.Descriptor
	d.Format = 6
	d.Interfaces = append(d.Interfaces, corepackage.Interface{ID: "fes.media.blob", Major: 1, Required: true},
		corepackage.Interface{ID: "fes.media.blob-stream", Major: 1, Required: true})
	slot := func(id, extension string, index, maximum int64) corepackage.MediaSlotDescriptor {
		return corepackage.MediaSlotDescriptor{ID: id, Kind: "cartridge", Transport: "mister-ioctl", TargetIndex: index,
			Extensions: []string{extension}, MinBytes: 1, MaxBytes: maximum}
	}
	d.Media = &corepackage.MediaDeclaration{Slots: []corepackage.MediaSlotDescriptor{
		slot("cartridge", ".col", 1, 1<<20), slot("sg1000_cartridge", ".sg", 2, 48<<10)}}
	d.Firmware = &corepackage.FirmwareDeclaration{Slots: []corepackage.FirmwareSlotDescriptor{{ID: "coleco_bios", Required: true,
		Delivery: "mister-ioctl", WhenExtensions: []string{".col"},
		Files: []corepackage.FirmwareFileDescriptor{{Role: "bios", Sizes: []int64{8192}}}}}}
	supported := []Protocol2Interface{{ID: "fes.audio.pcm-s16-stereo-48k", Major: 1}, {ID: "fes.fabric.de25-scanout", Major: 1, Minor: 3},
		{ID: "fes.fabric.video.display-plane", Major: 1}, {ID: "fes.media.blob", Major: 1}, {ID: "fes.media.blob-stream", Major: 1},
		{ID: "fes.video.fixed-720p60", Major: 1}, {ID: "fes.video.session-display", Major: 1}}
	r.Capabilities.ABIs = []Protocol2ABI{{ID: "fes.mister-shell", Major: 1, Interfaces: supported}}
	r.Capabilities.ActiveInterfaces = append([]Protocol2Interface(nil), supported...)
	r.Capabilities.MediaStream = &protocol.MediaStreamCapability{Interface: protocol.MediaStreamInterface(),
		MinBytes: 1, MaxBytes: uint32(protocol.MaxMediaStreamBytes), ChunkBytes: 512}
	if _, err := decodeProtocol2Response([]byte(responseLine(t, r))); err != nil {
		t.Fatalf("port with two slots rejected: %v", err)
	}
	d.Media.Slots[1].Transport = "removable"
	if _, err := decodeProtocol2Response([]byte(responseLine(t, r))); err == nil {
		t.Fatal("a slot outside the stream was accepted")
	}
}

func TestDreamcastFaultOnRuntimeSocket(t *testing.T) {
	idle := currentDE25Fixture(t, fixtureLines(t, "protocol-v2-de25-idle.jsonl")[0]) + "\n"
	const failure = `"error":{"code":"io_failed","phase":"transport","message":"private","expected":"dreamcast_memory_ok","observed":"dreamcast_memory_fault"}`
	stopped := strings.Replace(idle, `"error":null`, failure, 1)
	recovering := strings.Replace(stopped, `"state":"idle"`, `"state":"starting"`, 1)
	unrelated := strings.Replace(stopped, "dreamcast_memory_fault", "other", 1)
	server := newSequenceSocketFixture(t, []string{recovering, recovering, stopped, unrelated, idle})
	rt := NewRuntime(NewClient(server.path), "", time.Millisecond, time.Second)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	live, err := rt.ObserveRuntimeStatus(ctx)
	if err != nil || live.State != protocol.StateStopping || live.LastError == nil || live.LastError.Code != protocol.CodeDreamcastMemoryFault {
		t.Fatalf("recovery %+v, %v", live, err)
	}
	status := rt.Reconcile(ctx)
	if status.State != protocol.StateIdle || status.LastError == nil || status.LastError.Code != protocol.CodeDreamcastMemoryFault {
		t.Fatalf("startup reconciliation %+v", status)
	}
	if unrelated, err := rt.ObserveRuntimeStatus(ctx); err == nil || unrelated.LastError != nil {
		t.Fatalf("unrelated transport error misclassified: %+v", unrelated)
	}
	if clean, err := rt.ObserveRuntimeStatus(ctx); err != nil || clean.State != protocol.StateIdle || clean.LastError != nil {
		t.Fatalf("clean observation %+v, %v", clean, err)
	}
	for _, request := range server.wait(t) {
		if strings.TrimSpace(request) != `{"protocol":2,"operation":"status"}` {
			t.Fatalf("observation attempted mutation %q", request)
		}
	}
}

func TestProtocol2PublishesPadActionsForLoadedPackage(t *testing.T) {
	line := responseLine(t, misterShellResponse(t))
	for _, bad := range []string{`null`, `{"x":"jump","x":"fire"}`, `{"a":null}`, `{"x":"new\nline"}`, `{"foo":"cheat"}`, `{"x":"` + strings.Repeat("x", 33) + `"}`} {
		resp := strings.Replace(line, `"capabilities":{`, `"capabilities":{"pad_actions":`+bad+`,`, 1)
		if _, err := decodeProtocol2Response([]byte(resp)); err == nil {
			t.Fatalf("invalid button actions accepted: %s", bad)
		}
	}
	line = strings.Replace(line, `"capabilities":{`, `"capabilities":{"pad_actions":{"x":"light punch","start":"start"},`, 1)
	r, err := decodeProtocol2Response([]byte(line))
	if err != nil {
		t.Fatal(err)
	}
	a := activationFromProtocol2(r.ActivePackage.PackageID, r.ActivePackage.Descriptor, r)
	pkg := corePackageStatus(a)
	if pkg.PadActions["x"] != "light punch" {
		t.Fatalf("session lost actions: %v", pkg.PadActions)
	}
	pkg.PadActions["x"] = "mutated"
	if a.PadActions["x"] != "light punch" {
		t.Fatal("status shared the loaded package map")
	}
}

func TestArcadeActionRefreshMatchesShellGeneration(t *testing.T) {
	status := misterShellResponse(t)
	status.Capabilities.PadActions = map[string]string{"a": "SHOOT", "b": "BOMB"}
	ctrl := &portControl{response: status}
	runtime := &Runtime{control: ctrl, healthTimeout: time.Second}
	pkg, gen := status.ActivePackage.PackageID, *status.Generation
	if actions, ok := runtime.PadActions(t.Context(), pkg, gen); !ok || actions["a"] != "SHOOT" || actions["b"] != "BOMB" {
		t.Fatal("missing arcade actions", actions)
	}
	if _, ok := runtime.PadActions(t.Context(), pkg, gen+1); ok {
		t.Fatal("accepted stale actions")
	}
	ctrl.response.ActivePackage.Descriptor.Target.ProgrammingProfile = "another-profile"
	if _, ok := runtime.PadActions(t.Context(), pkg, gen); ok {
		t.Fatal("accepted foreign actions")
	}
}
