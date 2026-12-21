package rooms

import (
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/internal/localcores"
)

func TestKitCoresUseCatalogNameAndTitlesStayVerbatim(t *testing.T) {
	pkg, media := strings.Repeat("a", 64), strings.Repeat("b", 64)
	saved := preparedComputer("diagnostic-zx81", "ZX81 HIL790", "fes.zx81")
	saved.PackageID, saved.Media = pkg, []hostclient.SlotMedia{{Unit: 0, Role: "blob", MediaID: media}}
	svc := &fakeServices{games: []hostclient.Game{saved}}
	pack := memPack(t, "names", `
function load()
  kit.cores(function(v) cores=v end)
  library.query({platform="fpga"}, function(v) games=v end)
end
function draw() gfx.text("Names",0,0) end
`, nil)
	local := &fakeLocalCores{cores: []localcores.Core{
		{CoreID: "fes.pong", PackageID: pkg, Name: "Pong HIL790 test", Launchable: true},
		{CoreID: "community.demo", PackageID: strings.Repeat("c", 64), Name: "Demo core", Launchable: true},
	}}
	catalogNames := map[string]string{"fes.pong": "Pong"}
	coreName := func(coreID, fallback string) string {
		if name := catalogNames[coreID]; name != "" {
			return name
		}
		return fallback
	}
	r := newRoom(t, pack, Options{Services: svc, Local: local, CoreName: coreName})
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	stepUntil(t, r, func(Frame) bool { return r.CheckGlobal(`cores ~= nil and games ~= nil`) == nil })
	for _, check := range []string{
		`cores[1].name == "Pong" and cores[1].core_id == "fes.pong" and cores[1].package_id == "` + pkg + `"`,
		`cores[2].name == "Demo core"`,
		`games[1].title == "ZX81 HIL790" and games[1].media[1].media_id == "` + media + `"`,
	} {
		if err := r.CheckGlobal(check); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSystemsUseCanonicalNameOnceAndKeepCustomTitle(t *testing.T) {
	generated := preparedComputer("generated-coleco", "ColecoVision", "fes.coleco")
	custom := preparedComputer("custom-zx81", "My ZX81 HIL790", "fes.zx81")
	r := newRoom(t, examplePack(t, "example.computers"), Options{Services: &fakeServices{games: []hostclient.Game{generated, custom}}, Index: NewIndex(Examples())})
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	f := stepUntil(t, r, func(f Frame) bool { return frameHas(f, "ColecoVision") && frameHas(f, custom.Title) })
	text := frameText(f)
	if strings.Contains(text, "ColecoVision  ·  ColecoVision") || !strings.Contains(text, "Sinclair ZX81  ·  "+custom.Title) {
		t.Fatalf("machine/title naming is duplicated or loses the custom title: %s", text)
	}
}

func TestPreparedSetupTitleKeepsCustomTitleAndMediaBinding(t *testing.T) {
	game := preparedComputer("custom-title", "My ZX81 HIL790", "fes.zx81")
	game.PackageID = strings.Repeat("a", 64)
	game.Media = []hostclient.SlotMedia{{Unit: 0, Role: "blob", MediaID: strings.Repeat("b", 64)}}
	r := loadSystemWorkbench(t, &fakeServices{games: []hostclient.Game{game}}, game.ID, game.CoreID)
	f := stepUntil(t, r, func(f Frame) bool { return frameHas(f, game.Title) && frameHas(f, "Start machine") })
	if !frameHas(f, "Sinclair ZX81 setup") {
		t.Fatalf("setup header did not use its model: %s", frameText(f))
	}
	r.Activate("media")
	actions := r.TakeActions()
	if len(actions) != 1 || actions[0].GameID != game.ID || actions[0].PackageID != game.PackageID || actions[0].ExpectedMediaID != game.Media[0].MediaID || actions[0].CoreID != game.CoreID {
		t.Fatalf("title projection changed the selected medium: %+v", actions)
	}
}
