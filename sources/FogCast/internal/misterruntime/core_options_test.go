package misterruntime

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
)

// portControl is a runtime with a MiSTer port whose "Border" setting shows
// only in PAL, and whose "Mapper" shows only once a file is loaded.
type portControl struct {
	Control
	response Protocol2Response
	region   uint
	border   uint
	mapper   uint
	loaded   bool
	refuse   uint
	events   []string
}

func (c *portControl) reply() Protocol2Response { return c.response }

func (c *portControl) Protocol2Status(context.Context) (Protocol2Response, error) {
	return c.reply(), nil
}

func (c *portControl) LoadMedia(context.Context, string) (Protocol2Response, error) {
	return c.reply(), nil
}

func (c *portControl) LoadMediaStream(context.Context, string, protocol.DevelopmentMediaBinding, uint32) (Protocol2Response, error) {
	c.loaded = true
	c.events = append(c.events, "file")
	return c.reply(), nil
}

func (c *portControl) CoreOptions(_ context.Context, req protocol.CoreOptionsRequest, packageID string, generation uint64) (Protocol2Response, protocol.CoreOptions, error) {
	if packageID != c.response.ActivePackage.PackageID || generation != *c.response.Generation {
		return Protocol2Response{Error: &Protocol2Error{Code: "invalid_request"}}, protocol.CoreOptions{}, nil
	}
	if req.Set != nil {
		if req.Set.ID == c.refuse {
			return Protocol2Response{Error: &Protocol2Error{Code: "invalid_request"}}, protocol.CoreOptions{}, nil
		}
		switch req.Set.ID {
		case 70:
			c.region = req.Set.Value
			c.events = append(c.events, "region")
		case 20:
			c.border = req.Set.Value
			c.events = append(c.events, "border")
		case 21:
			c.mapper = req.Set.Value
			c.events = append(c.events, "mapper")
		}
	}
	options := []protocol.CoreOption{{ID: 70, Label: "Region", Values: []string{"NTSC", "PAL"}, Value: c.region},
		{ID: 20, Page: "Video", Label: "Border", Values: []string{"Off", "On"}, Value: c.border, Disabled: c.region != 1}}
	if c.loaded {
		options = append(options, protocol.CoreOption{ID: 21, Label: "Mapper", Values: []string{"Auto", "One", "Two"}, Value: c.mapper})
	}
	return c.reply(), protocol.CoreOptions{Options: options}, nil
}

func portWithFiles(t *testing.T) Protocol2Response {
	t.Helper()
	r := misterShellResponse(t)
	r.ActivePackage.Descriptor.Interfaces = append(r.ActivePackage.Descriptor.Interfaces,
		corepackage.Interface{ID: "fes.media.blob", Major: 1, Required: true}, corepackage.Interface{ID: "fes.media.blob-stream", Major: 1, Required: true})
	supported := []Protocol2Interface{{ID: "fes.audio.pcm-s16-stereo-48k", Major: 1}, {ID: "fes.fabric.de25-scanout", Major: 1, Minor: 3},
		{ID: "fes.fabric.video.display-plane", Major: 1}, {ID: "fes.media.blob", Major: 1}, {ID: "fes.media.blob-stream", Major: 1},
		{ID: "fes.video.fixed-720p60", Major: 1}, {ID: "fes.video.session-display", Major: 1}}
	r.Capabilities.ABIs = []Protocol2ABI{{ID: "fes.mister-shell", Major: 1, Interfaces: supported}}
	r.Capabilities.ActiveInterfaces = append([]Protocol2Interface(nil), supported...)
	r.Capabilities.MediaStream = &protocol.MediaStreamCapability{Interface: protocol.MediaStreamInterface(),
		MinBytes: 1, MaxBytes: uint32(protocol.MaxMediaStreamBytes), ChunkBytes: 512}
	return r
}

func TestAPortStartsWithTheUsersSettings(t *testing.T) {
	root := filepath.Join(t.TempDir(), "options")
	ctx := context.Background()
	status := portWithFiles(t)
	coreID := status.ActivePackage.Descriptor.Core.ID
	b := protocol.DevelopmentMediaBinding{PackageID: status.ActivePackage.PackageID, Generation: *status.Generation}
	set := func(rt *Runtime, id, value uint) {
		t.Helper()
		if _, apiErr := rt.CoreOptions(ctx, protocol.CoreOptionsRequest{Set: &protocol.CoreOptionChange{ID: id, Value: value}}, b); apiErr != nil {
			t.Fatalf("set %d=%d: %v", id, value, apiErr)
		}
	}
	first := &portControl{response: status, loaded: true}
	rt := NewRuntime(first, "", 0, 0, WithCoreOptionsRoot(root))
	set(rt, 70, 1)
	set(rt, 20, 1)
	set(rt, 21, 1)
	set(rt, 21, 2)

	load := func(control *portControl) *portControl {
		t.Helper()
		stream := b
		stream.Stream = true
		if apiErr := NewRuntime(control, "", 0, 0, WithCoreOptionsRoot(root)).LoadDevelopmentMedia(ctx, 4, strings.NewReader("game"), stream); apiErr != nil {
			t.Fatal(apiErr)
		}
		return control
	}
	// Settings the core shows go ahead of the file, in the order they appear;
	// one that needs the game follows it.
	second := load(&portControl{response: status})
	if want := []string{"region", "border", "file", "mapper"}; !reflect.DeepEqual(second.events, want) || second.mapper != 2 {
		t.Fatalf("events=%v mapper=%d", second.events, second.mapper)
	}
	// A refused setting keeps neither the others nor the game from starting.
	refused := load(&portControl{response: status, refuse: 20})
	if want := []string{"region", "file", "mapper"}; !reflect.DeepEqual(refused.events, want) {
		t.Fatalf("events=%v", refused.events)
	}
	// Going back to the default forgets the choice, and leaves the setting it
	// greyed out alone.
	set(rt, 70, 0)
	if third := load(&portControl{response: status}); !reflect.DeepEqual(third.events, []string{"file", "mapper"}) {
		t.Fatalf("events=%v", third.events)
	}
	// A damaged file is no reason to refuse the game, and the next choice replaces it.
	path := filepath.Join(root, coreID+".json")
	if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if fourth := load(&portControl{response: status}); !reflect.DeepEqual(fourth.events, []string{"file"}) {
		t.Fatalf("events=%v", fourth.events)
	}
	set(rt, 70, 1)
	var saved []savedCoreOption
	data, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(data, &saved) != nil || !reflect.DeepEqual(saved, []savedCoreOption{{Label: "Region", Value: "PAL", Index: 1}}) {
		t.Fatalf("saved %s, %v", data, err)
	}
}

func TestASavedChoiceFollowsItsNameInANewBuild(t *testing.T) {
	saved := savedCoreOption{Label: "Region", Value: "PAL", Index: 1}
	for _, tc := range []struct {
		values []string
		want   uint
		found  bool
	}{
		{[]string{"NTSC", "PAL"}, 1, true},
		{[]string{"Auto", "NTSC", "PAL"}, 2, true},
		{[]string{"NTSC", "Dendy"}, 0, false},
		{[]string{"PAL", "PAL"}, 1, true},
	} {
		if got, found := saved.choice(protocol.CoreOption{Label: "Region", Values: tc.values}); got != tc.want || found != tc.found {
			t.Errorf("%v: (%d, %t)", tc.values, got, found)
		}
	}
}

func TestCoreOptionsWireAndIdentity(t *testing.T) {
	status := portWithFiles(t)
	line := strings.TrimSpace(responseLine(t, status)) + "\n"
	listed := strings.TrimSuffix(strings.TrimSpace(line), "}") +
		`,"core_options":[{"id":70,"label":"Region","values":["NTSC","PAL"],"value":1}]}` + "\n"
	socket := newSequenceSocketFixture(t, []string{line, listed, line, listed, line, line, line})
	rt := NewRuntime(NewClient(socket.path), "", 0, 0, WithCoreOptionsRoot(t.TempDir()))
	b := protocol.DevelopmentMediaBinding{PackageID: status.ActivePackage.PackageID, Generation: *status.Generation}
	ctx := context.Background()
	got, apiErr := rt.CoreOptions(ctx, protocol.CoreOptionsRequest{}, b)
	if apiErr != nil || len(got.Options) != 1 || got.Options[0].Label != "Region" || got.Options[0].Value != 1 {
		t.Fatalf("read = (%+v, %v)", got, apiErr)
	}
	if _, apiErr = rt.CoreOptions(ctx, protocol.CoreOptionsRequest{Set: &protocol.CoreOptionChange{ID: 70, Value: 1}}, b); apiErr != nil {
		t.Fatal(apiErr)
	}
	// A success that lists no settings is not one.
	if _, apiErr = rt.CoreOptions(ctx, protocol.CoreOptionsRequest{}, b); apiErr == nil {
		t.Fatal("a reply without settings was accepted")
	}
	stale := b
	stale.Generation++
	if _, apiErr = rt.CoreOptions(ctx, protocol.CoreOptionsRequest{}, stale); apiErr == nil || apiErr.Code != protocol.CodeBusy {
		t.Fatalf("stale generation: %v", apiErr)
	}
	requests := socket.wait(t)
	id := b.PackageID
	if want := `{"protocol":2,"operation":"core_options","expected_package_id":"` + id + `","expected_generation":`; !strings.HasPrefix(requests[1], want) || strings.Contains(requests[1], `"id"`) {
		t.Fatalf("read frame %s", requests[1])
	}
	if want := `"operation":"set_core_option"`; !strings.Contains(requests[3], want) || !strings.Contains(requests[3], `"id":70,"value":1}`) {
		t.Fatalf("set frame %s", requests[3])
	}
}
