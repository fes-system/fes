package tenfoot

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/internal/testwait"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/ui/gfx"
	"github.com/fes-system/fes/sources/software/ui/rooms"
	"github.com/fes-system/fes/sources/software/ui/shared"
)

func TestLibraryPlayDestinationFailsClosedOnUnknownReadyBlock(t *testing.T) {
	t.Parallel()
	base := availableGame("fpga-data-storm", "Data Storm", "sms")
	base.Execution = "fpga_native"
	ready := false
	cases := []struct {
		name  string
		block string
		label string
	}{
		{name: "empty", block: "", label: "Unavailable"},
		{name: "unknown", block: "not_a_real_block", label: "Unavailable"},
		{name: "ensure_in_progress", block: string(hostclient.LaunchEnsureProgress), label: "Checking"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			game := base
			game.ReadyHere = &ready
			game.ReadyBlock = tc.block
			dest := libraryPlayDestination(game)
			if dest.Availability.Label() != tc.label || dest.Confirm() == rooms.ConfirmLaunch || dest.Action == "Play" || dest.Status == "Ready to play." || dest.Availability.Label() == "Ready" {
				t.Fatalf("%s %+v confirm %v", tc.name, dest, dest.Confirm())
			}
			if reason := launchBlockReason(game); reason == "" {
				t.Fatal("launch allowed")
			}
			if tc.label == "Checking" && (dest.Availability.Label() != "Checking" || dest.Status != rooms.CheckingStatus) {
				t.Fatalf("checking %+v", dest)
			}
		})
	}
}

func TestLaunchBlockReasonMirrorsWebUI(t *testing.T) {
	t.Parallel()
	ready := availableGame("snes-mario", "Mario", "snes")
	cases := []struct {
		name string
		game hostclient.Game
		want string
	}{
		{name: "ready", game: ready, want: ""},
		{name: "browse-only", game: hostclient.Game{ID: ready.ID, Title: ready.Title, System: ready.System, State: "available", RootOnline: true, Launchable: false}, want: "This platform is browse-only on this host."},
		{name: "missing", game: hostclient.Game{ID: ready.ID, Title: ready.Title, System: ready.System, State: "missing", RootOnline: false, Launchable: true}, want: "This game's source is offline."},
		{name: "offline", game: hostclient.Game{ID: ready.ID, Title: ready.Title, System: ready.System, State: "available", RootOnline: false, Launchable: true}, want: "This game's source is offline."},
		{name: "invalid", game: hostclient.Game{ID: ready.ID, Title: ready.Title, System: ready.System, State: "invalid", RootOnline: true, Launchable: true}, want: "This ROM can't be read."},
		{name: "not-ready", game: hostclient.Game{ID: ready.ID, Title: ready.Title, System: ready.System, State: "scanning", RootOnline: true, Launchable: true}, want: "This game isn't ready to launch."},
		{name: "frogger-missing-firmware", game: hostclient.Game{ID: "fpga-frogger", Title: "Frogger", System: "fpga", State: "available", RootOnline: true, Launchable: true, FirmwareRequired: true}, want: "Required machine firmware is missing. Import it before Play."},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := launchBlockReason(tc.game); got != tc.want {
				t.Fatalf("launchBlockReason() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestPresentationRetryDelayDoublesUntilCap(t *testing.T) {
	t.Parallel()
	if got := presentationRetryDelay(1); got != presentationRetryMin {
		t.Fatalf("first = %s", got)
	}
	if got := presentationRetryDelay(2); got != 2*presentationRetryMin {
		t.Fatalf("second = %s", got)
	}
	if got := presentationRetryDelay(8); got != presentationRetryMax {
		t.Fatalf("capped = %s", got)
	}
}

func TestPresentationCompleteTreatsReadyWithoutAttributionAsOffline(t *testing.T) {
	t.Parallel()
	if presentationComplete("offline", "") {
		t.Fatal("offline should retry")
	}
	if presentationComplete("ready", "") {
		t.Fatal("ready without attribution should retry")
	}
	if presentationComplete("ready", "   ") {
		t.Fatal("ready with blank attribution should retry")
	}
	if !presentationComplete("ready", "Data from IGDB.com") {
		t.Fatal("ready with validated attribution is complete")
	}
	for _, state := range []string{"disabled", "unconfigured", "no_match", "ambiguous"} {
		if !presentationComplete(state, "") {
			t.Fatalf("%s remains complete without attribution", state)
		}
	}
}

func TestFocusDetailMetaLineAndWrap(t *testing.T) {
	t.Parallel()
	got := shared.FocusDetail{Platform: "Super NES", Year: "1985", Genre: "Platform"}.MetaLine()
	if got != "Super NES  ·  1985  ·  Platform" {
		t.Fatalf("meta = %q", got)
	}
	got = shared.FocusDetail{Platform: "Super NES", Year: "1985", Genre: "Platform", Attribution: "Data from IGDB.com"}.MetaLine()
	if got != "Super NES  ·  1985  ·  Platform  ·  Data from IGDB.com" {
		t.Fatalf("attributed meta = %q", got)
	}
	facts := shared.FocusDetail{Platform: "Super NES", Year: "1985", Genre: "Platform", Attribution: "Data from IGDB.com"}.MetaFacts()
	if facts != "Super NES  ·  1985  ·  Platform" {
		t.Fatalf("facts = %q", facts)
	}
	lines := wrapWords("Jump on turtles and save the princess from the castle.", 20, 2)
	if len(lines) != 2 || !strings.HasPrefix(lines[0], "Jump") {
		t.Fatalf("lines = %#v", lines)
	}
}

func TestLayoutDetailMetaReservesAttribution(t *testing.T) {
	t.Parallel()
	d := shared.FocusDetail{
		Platform:    "Super Nintendo Entertainment System",
		Year:        "1985",
		Genre:       "Platform",
		Attribution: "Data from IGDB.com",
	}
	const maxWidth = 280
	facts, factsX, factsW, attr, attrX, attrW := layoutDetailMeta(d, 24, maxWidth, 16)
	if attr != "Data from IGDB.com" {
		t.Fatalf("attr = %q", attr)
	}
	if facts == "" || factsW < 1 || attrW < 1 {
		t.Fatalf("layout facts=%q factsW=%d attrW=%d", facts, factsW, attrW)
	}
	if attrX <= factsX || factsX != 24 {
		t.Fatalf("positions factsX=%d attrX=%d", factsX, attrX)
	}
	if factsW+detailMetaGap+attrW != maxWidth {
		t.Fatalf("widths facts=%d gap=%d attr=%d max=%d", factsW, detailMetaGap, attrW, maxWidth)
	}
	face := goRegularFace(t, 16)
	if gfx.FitFace(face, attr, attrW) != attr {
		t.Fatalf("attribution clipped to %q", gfx.FitFace(face, attr, attrW))
	}
	clippedFacts := gfx.FitFace(face, facts, factsW)
	if strings.Contains(clippedFacts, "IGDB") {
		t.Fatalf("facts include attribution: %q", clippedFacts)
	}
}

func waitSnapshot(t *testing.T, app *App, ok func(Snapshot) bool) {
	t.Helper()
	deadline := time.Now().Add(testwait.Timeout)
	var snap Snapshot
	for time.Now().Before(deadline) {
		app.Tick(time.Now())
		snap = app.Snapshot()
		if ok(snap) {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timeout status=%q room=%q room_err=%q launch=%#v detail=%#v", snap.Status, snap.Room.ID, snap.Room.Err, snap.Launch, snap.FocusDetail)
}

func availableGame(id, title, system string) hostclient.Game {
	return hostclient.Game{ID: id, Title: title, System: system, Launchable: true, State: "available", RootOnline: true}
}

func mustPNG(t *testing.T, w, h int, c color.RGBA) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func mustJPEG(t *testing.T, w, h int, c color.RGBA) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestDreamcastMemoryNoticeFollowsLiveSession(t *testing.T) {
	app := catalogApp()
	// The kit opens a room with its own footer. A status string alone
	// does not prove that the player sees it.
	footer := func(snap Snapshot) string {
		snap.Room = RoomSnapshot{Open: true, ID: defaultHomeID, NoPanel: true,
			Width: snap.Screen.contentWidth(), Height: snap.Screen.contentHeight()}
		return renderRoomLabelSource(t, snap, "session-notice")
	}
	for _, state := range []protocol.State{protocol.StateStopping, protocol.StateIdle, protocol.StateFailed} {
		app.applySessionLocked(hostclient.SessionResult{State: string(state), NoticeCode: protocol.CodeDreamcastMemoryFault})
		snap := app.Snapshot()
		if got, want := footer(snap), protocol.DreamcastMemoryNotice(state); got != want || snap.Status != want {
			t.Fatalf("state %q: footer %q, status %q, want %q", state, got, snap.Status, want)
		}
	}
	app.applySessionLocked(hostclient.SessionResult{State: "idle"})
	if snap := app.Snapshot(); strings.Contains(snap.Status, "Dreamcast") || footer(snap) != "" {
		t.Fatal("stale memory fault after fresh status")
	}
}

// launchTitle starts a title the way a room's Confirm does.
func launchTitle(app *App, game hostclient.Game) {
	app.mu.Lock()
	defer app.mu.Unlock()
	app.startLaunchGameLocked(game)
}
