package misterruntime

import (
	"context"
	"encoding/json"
	"sort"
	"testing"

	"github.com/fes-system/fes/sources/software/protocol"
)

func addProtocol2Interface(base map[string]any, id string, major, minor int) {
	caps := base["capabilities"].(map[string]any)
	appendUnique := func(list []any, extra map[string]any) []any {
		for _, item := range list {
			if item.(map[string]any)["id"] == id {
				return list
			}
		}
		list = append(list, extra)
		sort.Slice(list, func(i, j int) bool {
			return list[i].(map[string]any)["id"].(string) < list[j].(map[string]any)["id"].(string)
		})
		return list
	}
	caps["active_interfaces"] = appendUnique(caps["active_interfaces"].([]any), map[string]any{"id": id, "major": major, "minor": minor})
	for _, rawABI := range caps["abis"].([]any) {
		abi := rawABI.(map[string]any)
		if abi["id"] == "fes.computer" && int(abi["major"].(float64)) == 1 && int(abi["minor"].(float64)) == 1 {
			abi["interfaces"] = appendUnique(abi["interfaces"].([]any), map[string]any{"id": id, "major": major, "minor": minor})
		}
	}
	desc := base["active_package"].(map[string]any)["descriptor"].(map[string]any)
	desc["interfaces"] = appendUnique(desc["interfaces"].([]any), map[string]any{"id": id, "major": major, "minor": minor, "required": false})
}

func TestCpuHdmiClientAndRuntimeDispatch(t *testing.T) {
	var base map[string]any
	if err := json.Unmarshal([]byte(de25Pc386Status(t, "fes.pc386")), &base); err != nil {
		t.Fatal(err)
	}
	addProtocol2Interface(base, "fes.video.session-display", 1, 0)
	addProtocol2Interface(base, "fes.capture.pc386-native", 1, 0)
	statusLine, _ := json.Marshal(base)
	if _, err := decodeProtocol2Response(statusLine); err != nil {
		t.Fatalf("fixture invalid: %v", err)
	}
	pkgID := base["active_package"].(map[string]any)["package_id"].(string)
	generation := uint64(base["generation"].(float64))
	statusReply := func(state string) string {
		copyMap := make(map[string]any, len(base)+1)
		for k, v := range base {
			copyMap[k] = v
		}
		copyMap["cpu_hdmi"] = map[string]any{
			"state":            state,
			"scale":            "bilinear",
			"mode":             "beam",
			"stripes":          8,
			"crt":              "crt_full",
			"cpu":              3,
			"frames_presented": 42,
			"scale_write":      map[string]any{"calls": 42, "total_ns": 1000, "min_ns": 20, "max_ns": 30},
		}
		raw, _ := json.Marshal(copyMap)
		return string(raw) + "\n"
	}
	socket := newSequenceSocketFixture(t, []string{
		string(statusLine) + "\n",
		statusReply("running"),
		string(statusLine) + "\n",
		statusReply("running"),
		string(statusLine) + "\n",
		statusReply("stopped"),
	})
	client := NewClient(socket.path)
	runtime := NewRuntime(client, "", 0, 0)
	b := protocol.DevelopmentMediaBinding{PackageID: pkgID, Generation: generation, Target: "de25"}

	startReq := protocol.CpuHdmiRequest{Action: "start", Mode: "beam", Scale: "bilinear", CRT: "crt_full", Stripes: 8}
	got, apiErr := runtime.CpuHdmi(context.Background(), startReq, b)
	if apiErr != nil || got.State != "running" || got.Mode != "beam" || got.CRT != "crt_full" || got.FramesPresented != 42 {
		t.Fatalf("start = (%+v, %v)", got, apiErr)
	}
	got, apiErr = runtime.CpuHdmi(context.Background(), protocol.CpuHdmiRequest{Action: "status"}, b)
	if apiErr != nil || got.State != "running" {
		t.Fatalf("status = (%+v, %v)", got, apiErr)
	}
	got, apiErr = runtime.CpuHdmi(context.Background(), protocol.CpuHdmiRequest{Action: "stop"}, b)
	if apiErr != nil || got.State != "stopped" {
		t.Fatalf("stop = (%+v, %v)", got, apiErr)
	}

	frames := socket.wait(t)
	var cmd1, cmd3, cmd5 map[string]any
	if err := json.Unmarshal([]byte(frames[1]), &cmd1); err != nil {
		t.Fatal(err)
	}
	if cmd1["operation"] != "cpu_hdmi_start" || cmd1["mode"] != "beam" || cmd1["scale"] != "bilinear" || cmd1["crt"] != "crt_full" {
		t.Fatalf("unexpected start frame: %#v", cmd1)
	}
	if err := json.Unmarshal([]byte(frames[3]), &cmd3); err != nil {
		t.Fatal(err)
	}
	if cmd3["operation"] != "cpu_hdmi_status" || len(cmd3) != 2 {
		t.Fatalf("status frame must carry only protocol+operation, got %#v", cmd3)
	}
	if err := json.Unmarshal([]byte(frames[5]), &cmd5); err != nil {
		t.Fatal(err)
	}
	if cmd5["operation"] != "cpu_hdmi_stop" || len(cmd5) != 2 {
		t.Fatalf("stop frame must carry only protocol+operation, got %#v", cmd5)
	}
}

func TestCpuHdmiRejectsNonCaptureOrStaleGeneration(t *testing.T) {
	var base map[string]any
	if err := json.Unmarshal([]byte(de25Pc386Status(t, "fes.pc386")), &base); err != nil {
		t.Fatal(err)
	}
	addProtocol2Interface(base, "fes.video.session-display", 1, 0)
	statusLine, _ := json.Marshal(base)
	pkgID := base["active_package"].(map[string]any)["package_id"].(string)
	generation := uint64(base["generation"].(float64))

	socket := newSequenceSocketFixture(t, []string{string(statusLine) + "\n"})
	runtime := NewRuntime(NewClient(socket.path), "", 0, 0)
	b := protocol.DevelopmentMediaBinding{PackageID: pkgID, Generation: generation, Target: "de25"}
	if _, apiErr := runtime.CpuHdmi(context.Background(), protocol.CpuHdmiRequest{Action: "status"}, b); apiErr == nil || apiErr.Code != protocol.CodeBusy {
		t.Fatalf("expected BUSY for session missing fes.capture.pc386-native, got %v", apiErr)
	}
	_ = socket.wait(t)
}
