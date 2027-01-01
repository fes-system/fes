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
	response   Protocol2Response
	region     uint
	border     uint
	mapper     uint
	loaded     bool
	refuse     uint
	refuseFile bool
	events     []string
}

func (c *portControl) reply() Protocol2Response { return c.response }

func (c *portControl) Protocol2Status(context.Context) (Protocol2Response, error) {
	return c.reply(), nil
}

func (c *portControl) LoadMedia(context.Context, string) (Protocol2Response, error) {
	if c.refuseFile {
		return Protocol2Response{Error: &Protocol2Error{Code: "invalid_request"}}, nil
	}
	return c.reply(), nil
}

func (c *portControl) LoadMediaStream(context.Context, string, protocol.DevelopmentMediaBinding, uint32) (Protocol2Response, error) {
	if c.refuseFile {
		return Protocol2Response{Error: &Protocol2Error{Code: "invalid_request"}}, nil
	}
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
	// Explicitly pinning the default leaves the greyed-out setting alone.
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
	socket := newSequenceSocketFixture(t, []string{line, listed, line, listed, listed, line, line, line})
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
	if want := `"operation":"set_core_option"`; !strings.Contains(requests[4], want) || !strings.Contains(requests[4], `"id":70,"value":1}`) {
		t.Fatalf("set frame %s", requests[4])
	}
}

func TestCoreOptionsFollowStreamedGames(t *testing.T) {
	root := t.TempDir()
	ctx := t.Context()
	port := &portControl{response: portWithFiles(t)}
	rt := NewRuntime(port, "", 0, 0, WithCoreOptionsRoot(root))
	b := protocol.DevelopmentMediaBinding{PackageID: port.response.ActivePackage.PackageID, Generation: *port.response.Generation}
	load := func(id string) {
		t.Helper()
		stream := b
		stream.Stream, stream.GameID = true, id
		if id != "" {
			stream.BaseMediaID = strings.Repeat("a", 64)
		}
		if err := rt.LoadDevelopmentMedia(ctx, 4, strings.NewReader("game"), stream); err != nil {
			t.Fatal(err)
		}
		got, err := rt.CoreOptions(ctx, protocol.CoreOptionsRequest{}, b)
		if err != nil || !got.Valid() || got.GameID != id {
			t.Fatalf("stream %q: %+v, %v", id, got, err)
		}
	}
	edit := func(game string, id, value uint, reset bool) protocol.CoreOption {
		t.Helper()
		opts, err := rt.CoreOptions(ctx, protocol.CoreOptionsRequest{GameID: game, Reset: reset,
			Set: &protocol.CoreOptionChange{ID: id, Value: value}}, b)
		if err != nil || !opts.Valid() {
			t.Fatalf("edit %q %d=%d: %+v %v", game, id, value, opts, err)
		}
		for _, option := range opts.Options {
			if option.ID == id {
				return option
			}
		}
		t.Fatalf("edited option %d disappeared", id)
		return protocol.CoreOption{}
	}

	game := strings.Repeat("a", 256)
	load(game)
	edit("", 70, 1, false)
	region := edit(game, 70, 0, false)
	if region.Value != 0 || region.GameValue == nil || *region.GameValue != 0 || region.CoreValue == nil || *region.CoreValue != 1 {
		t.Fatalf("lost explicit NTSC over PAL: %+v", region)
	}
	edit(game, 21, 2, false)
	port.events = nil
	// A core edit shadowed by a game pin must leave the live value alone.
	mapper := edit("", 21, 1, false)
	if len(port.events) != 0 || mapper.Value != 2 || mapper.CoreValue == nil || *mapper.CoreValue != 1 || mapper.GameValue == nil || *mapper.GameValue != 2 {
		t.Fatalf("shadowed edit reached core: %+v, %v", mapper, port.events)
	}
	edit("", 21, 0, true)
	if len(port.events) != 0 || port.mapper != 2 {
		t.Fatal("resetting a parent changed the running game")
	}

	// If the daemon refuses the new file, recover the original selection
	// after the attempted switch and keep the original game identity.
	port.refuseFile = true
	rejected := b
	rejected.Stream, rejected.GameID, rejected.BaseMediaID = true, "other", strings.Repeat("b", 64)
	if err := rt.LoadDevelopmentMedia(ctx, 4, strings.NewReader("game"), rejected); err == nil {
		t.Fatal("expected a failed transfer")
	}
	if got, err := rt.CoreOptions(ctx, protocol.CoreOptionsRequest{}, b); err != nil || got.GameID != game ||
		port.region != 0 || port.mapper != 2 {
		t.Fatalf("refused transfer changed the running title: %+v, %v, %v", got, err, port.events)
	}
	port.refuseFile = false

	// Reuse the same package and generation. Unpinned rows revert to their
	// parents, even when the new game has no file at all.
	load("other")
	if port.region != 1 || port.mapper != 0 {
		t.Fatalf("previous game leaked into sibling: %+v", port)
	}
	// A fresh runtime still applies the stored game pin after FileIO.
	port = &portControl{response: portWithFiles(t)}
	rt = NewRuntime(port, "", 0, 0, WithCoreOptionsRoot(root))
	load(game)
	if port.region != 0 || port.mapper != 2 || !reflect.DeepEqual(port.events, []string{"file", "mapper"}) {
		t.Fatalf("wrong inherited region or mapper on restart: %v", port.events)
	}
	region = edit(game, 70, 0, true)
	if region.Value != 1 || region.GameValue != nil || region.CoreValue == nil || *region.CoreValue != 1 {
		t.Fatalf("reset did not resume inheritance: %+v", region)
	}
	region = edit("", 70, 0, false)
	if region.Value != 0 || region.CoreValue == nil || *region.CoreValue != 0 {
		t.Fatalf("lost core's explicit zero: %+v", region)
	}
	region = edit("", 70, 0, true)
	if region.Value != 0 || region.CoreValue != nil {
		t.Fatalf("reset left a core pin: %+v", region)
	}
	load("")
	if port.mapper != 0 {
		t.Fatal("anonymous stream retained the last title's settings")
	}
}

func TestCoreOptionsRejectUnboundOrUnavailableChoices(t *testing.T) {
	root := t.TempDir()
	ctx := t.Context()
	port := &portControl{response: portWithFiles(t)}
	rt := NewRuntime(port, "", 0, 0, WithCoreOptionsRoot(root))
	b := protocol.DevelopmentMediaBinding{PackageID: port.response.ActivePackage.PackageID, Generation: *port.response.Generation}
	stream := b
	stream.Stream, stream.GameID, stream.BaseMediaID = true, "one", strings.Repeat("a", 64)
	req := protocol.CoreOptionsRequest{GameID: "one", Set: &protocol.CoreOptionChange{ID: 70, Value: 1}}
	reject := func(request protocol.CoreOptionsRequest) {
		t.Helper()
		if _, err := rt.CoreOptions(ctx, request, b); err == nil {
			t.Fatalf("accepted %+v", request)
		}
		core := port.response.ActivePackage.Descriptor.Core.ID
		if picks := rt.optionPicks(core, "one"); len(picks.core) != 0 || len(picks.game) != 0 {
			t.Fatalf("persisted a rejected edit: %+v", picks)
		}
	}
	reject(req) // the client cannot declare its own active game
	if err := rt.LoadDevelopmentMedia(ctx, 4, strings.NewReader("game"), stream); err != nil {
		t.Fatal(err)
	}
	port.events = nil
	reject(protocol.CoreOptionsRequest{GameID: "two", Set: req.Set})
	reject(protocol.CoreOptionsRequest{GameID: "one", Set: &protocol.CoreOptionChange{ID: 20, Value: 1}}) // disabled
	reject(protocol.CoreOptionsRequest{GameID: "one", Set: &protocol.CoreOptionChange{ID: 70, Value: 2}}) // out of range
	reject(protocol.CoreOptionsRequest{GameID: "one", Set: &protocol.CoreOptionChange{ID: 22}})           // hidden
	port.refuse = 70
	reject(req)
	port.refuse = 0

	// Staging alone must never rebind the current settings.
	stream.GameID = "unloaded"
	if err := rt.LoadDevelopmentMedia(ctx, 4, strings.NewReader("no"), stream); err == nil {
		t.Fatal("short stream accepted")
	}
	got, err := rt.CoreOptions(ctx, protocol.CoreOptionsRequest{}, b)
	if err != nil || got.GameID != "one" {
		t.Fatalf("failed transfer changed binding: %+v, %v", got, err)
	}
	// Even a valid fresh generation, package or instance must bind its own file.
	port.response.RuntimeInstance = new(strings.Repeat("2", 32))
	reject(req)
	port.response = portWithFiles(t)
	b.Generation++
	port.response.Generation = &b.Generation
	reject(req)
	port.response = portWithFiles(t)
	b.Generation = *port.response.Generation
	b.PackageID = strings.Repeat("c", 64)
	port.response.ActivePackage.PackageID = b.PackageID
	reject(req)
	if len(port.events) != 0 {
		t.Fatalf("a rejected edit changed the port: %v", port.events)
	}
}

func TestCoreOptionsClearGameBindingAfterNonStreamReplacement(t *testing.T) {
	root := t.TempDir()
	ctx := t.Context()
	port := &portControl{response: portWithFiles(t)}
	rt := NewRuntime(port, "", 0, 0, WithCoreOptionsRoot(root))
	b := protocol.DevelopmentMediaBinding{PackageID: port.response.ActivePackage.PackageID, Generation: *port.response.Generation}

	stream := b
	stream.Stream, stream.GameID, stream.BaseMediaID = true, "game-a", strings.Repeat("a", 64)
	if err := rt.LoadDevelopmentMedia(ctx, 4, strings.NewReader("game"), stream); err != nil {
		t.Fatal(err)
	}
	if _, err := rt.CoreOptions(ctx, protocol.CoreOptionsRequest{
		GameID: "game-a",
		Set:    &protocol.CoreOptionChange{ID: 70, Value: 1},
	}, b); err != nil {
		t.Fatal(err)
	}

	// A refused non-stream upload must leave game-a bound.
	port.refuseFile = true
	if err := rt.LoadDevelopmentMedia(ctx, 4, strings.NewReader("blob"), b); err == nil {
		t.Fatal("expected refused non-stream upload to fail")
	}
	port.refuseFile = false
	if got, err := rt.CoreOptions(ctx, protocol.CoreOptionsRequest{}, b); err != nil || got.GameID != "game-a" {
		t.Fatalf("refused non-stream upload changed binding: %+v, %v", got, err)
	}

	// A confirmed non-stream replacement clears the prior library game binding
	// without overwriting its saved game-scoped settings.
	if err := rt.LoadDevelopmentMedia(ctx, 4, strings.NewReader("blob"), b); err != nil {
		t.Fatal(err)
	}
	got, err := rt.CoreOptions(ctx, protocol.CoreOptionsRequest{}, b)
	if err != nil || got.GameID != "" {
		t.Fatalf("expected cleared game binding after non-stream replacement, got %+v, err=%v", got, err)
	}
	if _, err := rt.CoreOptions(ctx, protocol.CoreOptionsRequest{
		GameID: "game-a",
		Set:    &protocol.CoreOptionChange{ID: 70, Value: 0},
	}, b); err == nil {
		t.Fatal("accepted game-scoped edit for game-a after non-stream replacement")
	}

	// Re-streaming game-a confirms its previously saved setting is intact.
	if err := rt.LoadDevelopmentMedia(ctx, 4, strings.NewReader("game"), stream); err != nil {
		t.Fatal(err)
	}
	if port.region != 1 {
		t.Fatalf("game-a saved setting was lost or overwritten: region=%d", port.region)
	}
}

// A port that has run once can be set up while it is stopped, for all its
// games or for one, and its next game starts with that.
func TestAStoppedPortKeepsItsMenu(t *testing.T) {
	root := filepath.Join(t.TempDir(), "options")
	ctx := context.Background()
	status := portWithFiles(t)
	core := status.ActivePackage.Descriptor.Core.ID
	b := protocol.DevelopmentMediaBinding{PackageID: status.ActivePackage.PackageID, Generation: *status.Generation,
		Stream: true, GameID: "demo", BaseMediaID: strings.Repeat("a", 64)}
	idle := NewRuntime(&portControl{}, "", 0, 0, WithCoreOptionsRoot(root))
	ask := func(req protocol.SavedCoreOptionsRequest) protocol.CoreOptions {
		t.Helper()
		req.CoreID = core
		got, apiErr := idle.SavedCoreOptions(ctx, req)
		if apiErr != nil || !got.Valid() {
			t.Fatalf("%+v: %+v %v", req, got, apiErr)
		}
		return got
	}
	if got := ask(protocol.SavedCoreOptionsRequest{}); len(got.Options) != 0 {
		t.Fatalf("a port that never ran has %+v", got.Options)
	}
	play := func(response Protocol2Response) *portControl {
		t.Helper()
		control := &portControl{response: response}
		media := b
		media.PackageID = response.ActivePackage.PackageID
		if apiErr := NewRuntime(control, "", 0, 0, WithCoreOptionsRoot(root)).LoadDevelopmentMedia(ctx, 4, strings.NewReader("game"), media); apiErr != nil {
			t.Fatal(apiErr)
		}
		return control
	}
	play(status)
	got := ask(protocol.SavedCoreOptionsRequest{})
	if len(got.Options) != 3 || got.Options[0].Label != "Region" || got.Options[2].Label != "Mapper" || got.Options[1].Disabled {
		t.Fatalf("kept menu %+v", got.Options)
	}
	got = ask(protocol.SavedCoreOptionsRequest{Set: &protocol.CoreOptionChange{ID: 70, Value: 1}})
	if v := got.Options[0].CoreValue; v == nil || *v != 1 {
		t.Fatalf("region %+v", got.Options[0])
	}
	got = ask(protocol.SavedCoreOptionsRequest{GameID: "demo", SetGame: true, Set: &protocol.CoreOptionChange{ID: 21, Value: 2}})
	if v := got.Options[2].GameValue; v == nil || *v != 2 || got.Options[2].CoreValue != nil || got.GameID != "demo" {
		t.Fatalf("mapper %+v", got.Options[2])
	}
	if c := play(status); c.region != 1 || c.mapper != 2 {
		t.Fatalf("the next game started with region %d, mapper %d", c.region, c.mapper)
	}
	if got = ask(protocol.SavedCoreOptionsRequest{GameID: "demo", SetGame: true, Set: &protocol.CoreOptionChange{ID: 21}, Reset: true}); got.Options[2].GameValue != nil {
		t.Fatalf("reset left %+v", got.Options[2])
	}
	for _, bad := range []protocol.SavedCoreOptionsRequest{
		{CoreID: core, Set: &protocol.CoreOptionChange{ID: 99, Value: 1}},
		{CoreID: core, Set: &protocol.CoreOptionChange{ID: 70, Value: 2}},
		{CoreID: core, SetGame: true, Set: &protocol.CoreOptionChange{ID: 70, Value: 1}},
		{CoreID: "../" + core},
	} {
		if _, apiErr := idle.SavedCoreOptions(ctx, bad); apiErr == nil || apiErr.Code != protocol.CodeBadRequest {
			t.Errorf("%+v: %v", bad, apiErr)
		}
	}
}
