package hostapi_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/fogcast"
	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/internal/hostapi"
	"github.com/fes-system/fes/sources/software/libraryuser"
	"github.com/fes-system/fes/sources/software/protocol"
)

func TestPlatformsEndpointIsEmptyWithoutLibraryQuery(t *testing.T) {
	response := serve(t, hostapi.New(&fakeService{}), http.MethodGet, "/api/v1/platforms")
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d %s", response.Code, response.Body.String())
	}
	if !strings.Contains(response.Body.String(), `"platforms"`) {
		t.Fatalf("body = %s", response.Body.String())
	}
}

type coreIdentityService struct {
	fakeService
	entries  []catalog.CoreEntry
	entryErr error
	variants []catalog.Game
}

func (s *coreIdentityService) CoreEntries(context.Context) ([]catalog.CoreEntry, error) {
	if s.entryErr != nil {
		return nil, s.entryErr
	}
	return append([]catalog.CoreEntry(nil), s.entries...), nil
}

func (s *coreIdentityService) GamesInGroup(context.Context, string) ([]catalog.Game, error) {
	return append([]catalog.Game(nil), s.variants...), nil
}

func TestNDSCoreEntryIsBrowseOnly(t *testing.T) {
	ds := catalog.Game{ID: "fpga-nds-old", Title: "Old setup", System: catalog.CorePlatform,
		Kind: catalog.SourceKindCorePackage, State: catalog.SourceStateAvailable, RootOnline: true, GroupKey: "old"}
	entry := catalog.CoreEntry{GameID: ds.ID, CoreID: protocol.NDSCore, PackageID: strings.Repeat("a", 64)}
	s := &coreIdentityService{fakeService: fakeService{game: ds}, entries: []catalog.CoreEntry{entry}, variants: []catalog.Game{ds}}
	check := func(game hostclient.Game) {
		t.Helper()
		if game.CoreID != entry.CoreID || game.PackageID != entry.PackageID || game.LaunchBlock() != hostclient.LaunchBrowseOnly {
			t.Fatalf("bare DS entry should remain identifiable but unplayable: %+v", game)
		}
	}
	detail := serve(t, hostapi.New(s), http.MethodGet, "/api/v1/games/"+ds.ID)
	var game hostclient.Game
	if detail.Code != http.StatusOK || json.Unmarshal(detail.Body.Bytes(), &game) != nil || len(game.Variants) != 1 {
		t.Fatal(detail.Body.String())
	}
	check(game)
	check(game.Variants[0])

	filtered := &filteredIdentityBatchService{
		queryCaptureFake: queryCaptureFake{page: catalog.Page{Games: []catalog.Game{ds}}},
		entries:          []catalog.CoreEntry{entry},
	}
	list := serve(t, hostapi.New(filtered), http.MethodGet, "/api/v1/games?platform=fpga&core_entry_kind=machine")
	var page struct{ Games []hostclient.Game }
	if list.Code != http.StatusOK || json.Unmarshal(list.Body.Bytes(), &page) != nil || len(page.Games) != 1 {
		t.Fatal(list.Body.String())
	}
	check(page.Games[0])
}

func TestGamesListAttachesCoreIDForCorePackages(t *testing.T) {
	service := &coreIdentityService{
		fakeService: fakeService{games: []catalog.Game{
			{ID: "fpga-zx81-maze", Title: "3D Monster Maze", System: catalog.CorePlatform, Kind: catalog.SourceKindCorePackage, State: catalog.SourceStateAvailable, RootOnline: true},
			{ID: "snes-mario-test", Title: "Mario", System: protocol.SystemSNES, Kind: catalog.SourceKindRaw, State: catalog.SourceStateAvailable, RootOnline: true},
		}},
		entries: []catalog.CoreEntry{
			{GameID: "fpga-zx81-maze", CoreID: "fes.zx81"},
			{GameID: "snes-mario-test", CoreID: "fes.snes"},
		},
	}
	response := serve(t, hostapi.New(service), http.MethodGet, "/api/v1/games")
	if response.Code != http.StatusOK {
		t.Fatal(response.Body.String())
	}
	body := response.Body.String()
	if !strings.Contains(body, `"core_id":"fes.zx81"`) || strings.Contains(body, `"core_id":"fes.snes"`) || strings.Count(body, `"core_id"`) != 1 {
		t.Fatalf("core identity %s", body)
	}

	service.fakeService.games = append(service.fakeService.games, catalog.Game{
		ID: "fpga-c64-game", Title: "Impossible Mission", System: catalog.CorePlatform,
		Kind: catalog.SourceKindCorePackage, State: catalog.SourceStateAvailable, RootOnline: true,
	})
	service.entries = append(service.entries, catalog.CoreEntry{GameID: "fpga-c64-game", CoreID: "fes.c64"})
	filtered := serve(t, hostapi.New(service), http.MethodGet, "/api/v1/games?core_id=fes.zx81")
	if filtered.Code != http.StatusOK {
		t.Fatal(filtered.Body.String())
	}
	if strings.Count(filtered.Body.String(), `"core_id":"fes.zx81"`) != 1 || strings.Contains(filtered.Body.String(), "fpga-c64-game") {
		t.Fatalf("core-filtered games = %s", filtered.Body.String())
	}

	service.game = catalog.Game{
		ID: "fpga-zx81-maze", Title: "3D Monster Maze", System: catalog.CorePlatform,
		Kind: catalog.SourceKindCorePackage, State: catalog.SourceStateAvailable, RootOnline: true,
		GroupKey: "zx81-maze",
	}
	service.variants = []catalog.Game{
		service.game,
		{ID: "fpga-c64-game", Title: "Impossible Mission", System: catalog.CorePlatform, Kind: catalog.SourceKindCorePackage, State: catalog.SourceStateAvailable, RootOnline: true, GroupKey: "zx81-maze"},
	}
	detail := serve(t, hostapi.New(service), http.MethodGet, "/api/v1/games/fpga-zx81-maze")
	if detail.Code != http.StatusOK {
		t.Fatal(detail.Body.String())
	}
	var result struct {
		CoreID   string `json:"core_id"`
		Variants []struct {
			ID     string `json:"id"`
			CoreID string `json:"core_id"`
		} `json:"variants"`
	}
	if err := json.Unmarshal(detail.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.CoreID != "fes.zx81" || len(result.Variants) != 2 || result.Variants[0].CoreID != "fes.zx81" || result.Variants[1].ID != "fpga-c64-game" || result.Variants[1].CoreID != "fes.c64" {
		t.Fatalf("detail %+v", result)
	}

	service.entries = []catalog.CoreEntry{{
		GameID: "fpga-c64-game", CoreID: "fes.c64",
		PackageID: strings.Repeat("cd", 32),
		Media:     []catalog.SlotMedia{{Unit: 0, Role: "disk", MediaID: strings.Repeat("ab", 32)}},
	}}
	service.game = catalog.Game{}
	service.variants = nil
	service.fakeService.games = []catalog.Game{{
		ID: "fpga-c64-game", Title: "Impossible Mission", System: catalog.CorePlatform,
		Kind: catalog.SourceKindCorePackage, State: catalog.SourceStateAvailable, RootOnline: true,
	}}
	media := serve(t, hostapi.New(service), http.MethodGet, "/api/v1/games")
	if media.Code != http.StatusOK {
		t.Fatal(media.Body.String())
	}
	mediaBody := media.Body.String()
	for _, want := range []string{`"core_id":"fes.c64"`, `"package_id":"` + strings.Repeat("cd", 32), `"role":"disk"`, `"media_id":"` + strings.Repeat("ab", 32)} {
		if !strings.Contains(mediaBody, want) {
			t.Fatalf("saved disk missing %s in %s", want, mediaBody)
		}
	}

	service.entryErr = errors.New("core entries unavailable")
	failed := serve(t, hostapi.New(service), http.MethodGet, "/api/v1/games")
	if failed.Code != http.StatusOK || strings.Contains(failed.Body.String(), `"core_id"`) {
		t.Fatalf("core entry failure leaked: %d %s", failed.Code, failed.Body.String())
	}
}

func TestGamesListDoesNotLookupMetadataAndKeepsIdentityFields(t *testing.T) {
	service := &fakeService{games: []catalog.Game{{
		ID: "snes-mario-test", Title: "Mario", System: protocol.SystemSNES,
		Kind: catalog.SourceKindRaw, State: catalog.SourceStateAvailable, RootOnline: true,
	}}}
	response := serve(t, hostapi.New(service), http.MethodGet, "/api/v1/games")
	if response.Code != http.StatusOK {
		t.Fatal(response.Body.String())
	}
	var result struct {
		Games []struct {
			ID         string `json:"id"`
			Platform   string `json:"platform"`
			Launchable bool   `json:"launchable"`
		} `json:"games"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Games) != 1 || result.Games[0].Platform != "snes" || !result.Games[0].Launchable {
		t.Fatalf("%+v", result.Games)
	}
}

func TestGamesListCorePackageUsesNativePlayUnlessNoABI(t *testing.T) {
	for _, test := range []struct {
		name      string
		execution string
		want      string
	}{
		{name: "recognized ABI", execution: fogcast.ExecutionFPGANative, want: `"execution":"fpga_native"`},
		{name: "no ABI fallback", execution: fogcast.ExecutionFPGADevelopment, want: `"execution":"fpga_development"`},
		{name: "default catalog row", want: `"execution":"fpga_native"`},
	} {
		t.Run(test.name, func(t *testing.T) {
			service := &fakeService{
				execution: test.execution,
				games: []catalog.Game{{
					ID: "fpga-coleco", Title: "ColecoVision", System: catalog.CorePlatform,
					Kind: catalog.SourceKindCorePackage, State: catalog.SourceStateAvailable, RootOnline: true,
				}},
			}
			response := serve(t, hostapi.New(service), http.MethodGet, "/api/v1/games")
			if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), test.want) {
				t.Fatalf("status=%d body=%s want %s", response.Code, response.Body.String(), test.want)
			}
		})
	}
}

type compositionFailService struct {
	fakeService
}

func (s *compositionFailService) CoreCompositions(context.Context, []string) (map[string]protocol.CoreComposition, error) {
	return nil, errors.New("corrupt household firmware")
}

func TestGamesListFailsClosedWhenCompositionEnrichmentFails(t *testing.T) {
	service := &compositionFailService{fakeService: fakeService{games: []catalog.Game{{
		ID: "fpga-frogger", Title: "Frogger", System: protocol.SystemSNES,
		Kind: catalog.SourceKindRaw, State: catalog.SourceStateAvailable, RootOnline: true,
	}}}}
	list := serve(t, hostapi.New(service), http.MethodGet, "/api/v1/games")
	if list.Code != http.StatusInternalServerError || !strings.Contains(list.Body.String(), `"code":"INTERNAL"`) {
		t.Fatalf("list leaked Ready after composition failure: %d %s", list.Code, list.Body.String())
	}
	if strings.Contains(list.Body.String(), `"firmware_required":false`) || strings.Contains(list.Body.String(), `"launchable":true`) {
		t.Fatalf("list body still looks Ready: %s", list.Body.String())
	}
	service.game = service.games[0]
	detail := serve(t, hostapi.New(service), http.MethodGet, "/api/v1/games/fpga-frogger")
	if detail.Code != http.StatusInternalServerError {
		t.Fatalf("detail leaked Ready after composition failure: %d %s", detail.Code, detail.Body.String())
	}
}

func TestGamesListMarksPromotedGBCPlatformLaunchable(t *testing.T) {
	service := &fakeService{games: []catalog.Game{{
		ID: "gbc-zelda-test", Title: "Zelda", System: protocol.SystemGameBoyColor,
		Kind: catalog.SourceKindRaw, State: catalog.SourceStateAvailable, RootOnline: true,
	}}}
	response := serve(t, hostapi.New(service), http.MethodGet, "/api/v1/games")
	if response.Code != http.StatusOK {
		t.Fatal(response.Body.String())
	}
	if !strings.Contains(response.Body.String(), `"launchable":true`) {
		t.Fatalf("GBC launchable flag missing: %s", response.Body.String())
	}
}

func TestGamesListOmitsRomCachedWhenTargetUnknown(t *testing.T) {
	service := &queryCaptureFake{page: catalog.Page{Games: []catalog.Game{{
		ID: "snes-mario-test", Title: "Mario", System: protocol.SystemSNES,
		Kind: catalog.SourceKindRaw, State: catalog.SourceStateAvailable, RootOnline: true,
		Content: &catalog.Content{SHA256: strings.Repeat("ab", 32), Size: 3, Extension: "sfc"},
	}}}}
	response := serve(t, hostapi.New(service), http.MethodGet, "/api/v1/games")
	if response.Code != http.StatusOK {
		t.Fatal(response.Body.String())
	}
	if strings.Contains(response.Body.String(), "rom_cached") {
		t.Fatalf("invented rom_cached: %s", response.Body.String())
	}
}

func TestGamesListSetsRomCachedFromTargetInventory(t *testing.T) {
	digest := strings.Repeat("ab", 32)
	service := &romCachedFake{
		queryCaptureFake: queryCaptureFake{page: catalog.Page{Games: []catalog.Game{
			{ID: "snes-mario-test", Title: "Mario", System: protocol.SystemSNES, Kind: catalog.SourceKindRaw, State: catalog.SourceStateAvailable, RootOnline: true, Content: &catalog.Content{SHA256: digest, Size: 3, Extension: "sfc"}},
			{ID: "snes-missing-test", Title: "Missing", System: protocol.SystemSNES, Kind: catalog.SourceKindRaw, State: catalog.SourceStateAvailable, RootOnline: true, Content: &catalog.Content{SHA256: strings.Repeat("cd", 32), Size: 3, Extension: "sfc"}},
			{ID: "pong", Title: "Pong", System: protocol.SystemPong, Kind: catalog.SourceKindBuiltin, State: catalog.SourceStateAvailable, RootOnline: true},
		}}},
		presence: map[string]bool{string(protocol.SystemSNES) + "/" + digest: true},
		known:    true,
	}
	response := serve(t, hostapi.New(service), http.MethodGet, "/api/v1/games")
	if response.Code != http.StatusOK {
		t.Fatal(response.Body.String())
	}
	var result struct {
		Games []struct {
			ID        string `json:"id"`
			ROMCached *bool  `json:"rom_cached"`
		} `json:"games"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Games) != 3 || result.Games[0].ROMCached == nil || !*result.Games[0].ROMCached {
		t.Fatalf("hit %#v", result.Games)
	}
	if result.Games[1].ROMCached == nil || *result.Games[1].ROMCached {
		t.Fatalf("miss %#v", result.Games[1])
	}
	if result.Games[2].ROMCached != nil {
		t.Fatalf("pong invented rom_cached %#v", result.Games[2])
	}
}

func TestLibraryCacheEndpointReportsROMBudget(t *testing.T) {
	service := &romCachedFake{cache: fogcast.LibraryCache{ROM: fogcast.ROMCacheStatus{UsedBytes: 8, MaxBytes: 64, FreeBytes: 56, Reachable: true}, SyncedUnix: 9}}
	response := serve(t, hostapi.New(service), http.MethodGet, "/api/v1/library/cache")
	if response.Code != http.StatusOK {
		t.Fatal(response.Body.String())
	}
	if !strings.Contains(response.Body.String(), `"used_bytes":8`) || !strings.Contains(response.Body.String(), `"reachable":true`) {
		t.Fatalf("body=%s", response.Body.String())
	}
}

type romCachedFake struct {
	queryCaptureFake
	presence map[string]bool
	known    bool
	cache    fogcast.LibraryCache
}

func (s *romCachedFake) ROMCachePresence(context.Context) (map[string]bool, bool) {
	return s.presence, s.known
}

func (s *romCachedFake) LibraryCache(context.Context) (fogcast.LibraryCache, error) {
	return s.cache, nil
}

func TestAttractEndpointReturnsBoundedPlaylistWithoutQueryService(t *testing.T) {
	response := serve(t, hostapi.New(&fakeService{}), http.MethodGet, "/api/v1/library/attract?limit=8")
	if response.Code != http.StatusOK {
		t.Fatal(response.Body.String())
	}
	if !strings.Contains(response.Body.String(), `"items"`) {
		t.Fatalf("body = %s", response.Body.String())
	}
}

type userStateFake struct {
	queryCaptureFake
	states map[string]libraryuser.State
}

func (s *userStateFake) SetFavorite(context.Context, string, bool) error { return nil }

func (s *userStateFake) LibraryState(_ context.Context, id string) (libraryuser.State, error) {
	return s.states[id], nil
}

func (s *userStateFake) LibraryStates(_ context.Context, ids []string) (map[string]libraryuser.State, error) {
	out := map[string]libraryuser.State{}
	for _, id := range ids {
		if state, ok := s.states[id]; ok {
			out[id] = state
		}
	}
	return out, nil
}

func TestGamesListAdmitsPlayCountAndLastPlayed(t *testing.T) {
	service := &userStateFake{
		queryCaptureFake: queryCaptureFake{page: catalog.Page{Games: []catalog.Game{{
			ID: "snes-mario-test", Title: "Mario", System: protocol.SystemSNES,
			Kind: catalog.SourceKindRaw, State: catalog.SourceStateAvailable, RootOnline: true,
		}}}},
		states: map[string]libraryuser.State{
			"snes-mario-test": {GameID: "snes-mario-test", PlayCount: 3, LastPlayedAt: 99, Favorite: true},
		},
	}
	response := serve(t, hostapi.New(service), http.MethodGet, "/api/v1/games")
	if response.Code != http.StatusOK {
		t.Fatal(response.Body.String())
	}
	if !strings.Contains(response.Body.String(), `"play_count":3`) || !strings.Contains(response.Body.String(), `"last_played_at":99`) || !strings.Contains(response.Body.String(), `"favorite":true`) {
		t.Fatalf("play stats missing: %s", response.Body.String())
	}

	plain := serve(t, hostapi.New(&queryCaptureFake{page: catalog.Page{Games: []catalog.Game{{
		ID: "snes-mario-test", Title: "Mario", System: protocol.SystemSNES,
		Kind: catalog.SourceKindRaw, State: catalog.SourceStateAvailable, RootOnline: true,
	}}}}), http.MethodGet, "/api/v1/games")
	if plain.Code != http.StatusOK {
		t.Fatal(plain.Body.String())
	}
	if strings.Contains(plain.Body.String(), "play_count") || strings.Contains(plain.Body.String(), "last_played_at") {
		t.Fatalf("zero play stats leaked: %s", plain.Body.String())
	}
}

func TestGamesListRejectsMalformedCursorAndInvalidSort(t *testing.T) {
	service := &queryFake{pageErr: catalog.ErrInvalidQuery}
	response := serve(t, hostapi.New(service), http.MethodGet, "/api/v1/games?cursor=not-a-cursor")
	if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), `"BAD_REQUEST"`) {
		t.Fatalf("cursor status = %d body=%s", response.Code, response.Body.String())
	}
	response = serve(t, hostapi.New(&fakeService{}), http.MethodGet, "/api/v1/games?sort=bogus")
	if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), `"BAD_REQUEST"`) {
		t.Fatalf("sort status = %d body=%s", response.Code, response.Body.String())
	}
}

type launchCompositionFake struct {
	launchableFake
	compositions map[string]protocol.CoreComposition
}

func (s *launchCompositionFake) CoreCompositions(context.Context, []string) (map[string]protocol.CoreComposition, error) {
	return s.compositions, nil
}

func TestGamesListFPGAColecoPackageLaunchableDespiteColecoPlatform(t *testing.T) {
	pkg := catalog.Game{
		ID: "fpga-donkey-kong-72a5215aeed0", Title: "Donkey Kong", System: protocol.SystemColecoVision,
		Kind: catalog.SourceKindCorePackage, State: catalog.SourceStateAvailable, RootOnline: true,
	}
	fpga := pkg
	fpga.ID = "fpga-frogger-ready"
	fpga.Title = "Frogger"
	fpga.System = catalog.CorePlatform
	raw := catalog.Game{
		ID: "coleco-donkey-kong-cart", Title: "Donkey Kong", System: protocol.SystemColecoVision,
		Kind: catalog.SourceKindRaw, State: catalog.SourceStateAvailable, RootOnline: true,
	}
	service := &launchCompositionFake{
		launchableFake: launchableFake{
			fakeService: fakeService{games: []catalog.Game{pkg, fpga, raw}, game: pkg},
			launchable:  map[protocol.System]bool{protocol.SystemColecoVision: false, catalog.CorePlatform: false},
		},
		compositions: map[string]protocol.CoreComposition{
			pkg.ID:  {FirmwareRequired: true, FirmwareReady: true},
			fpga.ID: {FirmwareRequired: true, FirmwareReady: true},
		},
	}
	handler := hostapi.New(service)
	list := serve(t, handler, http.MethodGet, "/api/v1/games")
	if list.Code != http.StatusOK {
		t.Fatal(list.Body.String())
	}
	var page struct {
		Games []hostclient.Game `json:"games"`
	}
	if err := json.Unmarshal(list.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Games) != 3 {
		t.Fatalf("games = %+v", page.Games)
	}
	byID := map[string]hostclient.Game{}
	for _, game := range page.Games {
		byID[game.ID] = game
	}
	for _, id := range []string{pkg.ID, fpga.ID} {
		game := byID[id]
		if !game.Launchable || game.LaunchBlock() != "" || !game.FirmwareRequired || !game.FirmwareReady {
			t.Fatalf("%s launchable=%v block=%q firmware=%v/%v", id, game.Launchable, game.LaunchBlock(), game.FirmwareRequired, game.FirmwareReady)
		}
	}
	cart := byID[raw.ID]
	if cart.Launchable || cart.LaunchBlock() != hostclient.LaunchBrowseOnly {
		t.Fatalf("raw coleco launchable=%v block=%q", cart.Launchable, cart.LaunchBlock())
	}

	detail := serve(t, handler, http.MethodGet, "/api/v1/games/"+pkg.ID)
	if detail.Code != http.StatusOK {
		t.Fatal(detail.Body.String())
	}
	var one hostclient.Game
	if err := json.Unmarshal(detail.Body.Bytes(), &one); err != nil {
		t.Fatal(err)
	}
	if !one.Launchable || one.LaunchBlock() != "" || !one.FirmwareRequired || !one.FirmwareReady {
		t.Fatalf("detail launchable=%v block=%q firmware=%v/%v", one.Launchable, one.LaunchBlock(), one.FirmwareRequired, one.FirmwareReady)
	}
}

func TestGamesListSendsDumpFieldsAndParsesQueryFacets(t *testing.T) {
	service := &queryCaptureFake{page: catalog.Page{Games: []catalog.Game{{
		ID: "snes-sonic-usa", Title: "Sonic (USA)", CanonicalTitle: "Sonic", Region: "usa",
		Revision: "a", DumpFlags: "", GroupKey: "snes\x1fsonic", VariantCount: 2, Year: "1991",
		System: protocol.SystemSNES, Kind: catalog.SourceKindRaw, State: catalog.SourceStateAvailable, RootOnline: true,
	}}}}
	response := serve(t, hostapi.New(service), http.MethodGet, "/api/v1/games?region=usa&hide_prerelease=1&sort=year&grouped=1&core_id=fes.zx81&core_id=fes.c64&core_system=c64")
	if response.Code != http.StatusOK {
		t.Fatal(response.Body.String())
	}
	if service.last.Region != "usa" || !service.last.HidePrerelease || service.last.Sort != catalog.SortYear || !service.last.Grouped || strings.Join(service.last.CoreIDs, ",") != "fes.zx81,fes.c64" ||
		len(service.last.CoreSystems) != 1 || service.last.CoreSystems[0] != "c64" {
		t.Fatalf("query = %#v", service.last)
	}
	if !strings.Contains(response.Body.String(), `"canonical_title":"Sonic"`) || !strings.Contains(response.Body.String(), `"variant_count":2`) {
		t.Fatalf("dump fields missing: %s", response.Body.String())
	}
}

func TestGameDetailIncludesBoundedVariants(t *testing.T) {
	usa := catalog.Game{
		ID: "snes-sonic-usa", Title: "Sonic (USA)", CanonicalTitle: "Sonic", Region: "usa",
		GroupKey: "snes\x1fsonic", System: protocol.SystemSNES, Kind: catalog.SourceKindRaw,
		State: catalog.SourceStateAvailable, RootOnline: true,
	}
	japan := catalog.Game{
		ID: "snes-sonic-japan", Title: "Sonic (Japan)", CanonicalTitle: "Sonic", Region: "japan",
		GroupKey: "snes\x1fsonic", System: protocol.SystemSNES, Kind: catalog.SourceKindRaw,
		State: catalog.SourceStateAvailable, RootOnline: true,
	}
	overflow := catalog.Game{
		ID: "snes-sonic-overflow", Title: "Sonic (Overflow)", CanonicalTitle: "Sonic", Region: "france",
		GroupKey: "snes\x1fsonic", System: protocol.SystemSNES, Kind: catalog.SourceKindRaw,
		State: catalog.SourceStateAvailable, RootOnline: true,
	}
	variants := []catalog.Game{usa, japan}
	for index := 0; index < catalog.MaxVariantLimit-1; index++ {
		variants = append(variants, catalog.Game{
			ID: fmt.Sprintf("snes-sonic-%02d", index), Title: fmt.Sprintf("Sonic (%02d)", index),
			CanonicalTitle: "Sonic", GroupKey: "snes\x1fsonic", System: protocol.SystemSNES,
			Kind: catalog.SourceKindRaw, State: catalog.SourceStateAvailable, RootOnline: true,
		})
	}
	variants[len(variants)-1] = overflow
	if len(variants) != catalog.MaxVariantLimit+1 {
		t.Fatalf("fixture size = %d, want %d", len(variants), catalog.MaxVariantLimit+1)
	}
	service := &groupedFake{fakeService: fakeService{game: usa}, variants: variants}
	response := serve(t, hostapi.New(service), http.MethodGet, "/api/v1/games/snes-sonic-usa")
	if response.Code != http.StatusOK {
		t.Fatal(response.Body.String())
	}
	var result struct {
		VariantCount int `json:"variant_count"`
		Variants     []struct {
			ID string `json:"id"`
		} `json:"variants"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.VariantCount != catalog.MaxVariantLimit+1 {
		t.Fatalf("variant_count = %d, want %d", result.VariantCount, catalog.MaxVariantLimit+1)
	}
	if len(result.Variants) != catalog.MaxVariantLimit {
		t.Fatalf("variants = %d, want %d", len(result.Variants), catalog.MaxVariantLimit)
	}
	ids := make([]string, 0, len(result.Variants))
	for _, variant := range result.Variants {
		ids = append(ids, variant.ID)
	}
	if !strings.Contains(strings.Join(ids, ","), "snes-sonic-japan") {
		t.Fatalf("bounded variants missing japan: %v", ids)
	}
	if strings.Contains(strings.Join(ids, ","), "snes-sonic-overflow") {
		t.Fatalf("bounded variants included overflow: %v", ids)
	}
}

func TestFacetsEndpointReturnsEmptyWithoutCatalog(t *testing.T) {
	response := serve(t, hostapi.New(&fakeService{}), http.MethodGet, "/api/v1/library/facets")
	if response.Code != http.StatusOK {
		t.Fatal(response.Body.String())
	}
	if !strings.Contains(response.Body.String(), `"genres"`) || !strings.Contains(response.Body.String(), `"years"`) {
		t.Fatalf("body = %s", response.Body.String())
	}
}

type queryFake struct {
	fakeService
	pageErr error
}

func (s *queryFake) QueryGames(_ context.Context, query catalog.Query) (catalog.Page, error) {
	return catalog.Page{}, s.pageErr
}

func (s *queryFake) Platforms(context.Context) ([]catalog.PlatformInfo, error) {
	return nil, nil
}

type queryCaptureFake struct {
	fakeService
	page catalog.Page
	last catalog.Query
}

func (s *queryCaptureFake) QueryGames(_ context.Context, query catalog.Query) (catalog.Page, error) {
	s.last = query
	return s.page, nil
}

func (s *queryCaptureFake) Platforms(context.Context) ([]catalog.PlatformInfo, error) {
	return nil, nil
}

type groupedFake struct {
	fakeService
	variants []catalog.Game
}

func (s *groupedFake) GamesInGroup(context.Context, string) ([]catalog.Game, error) {
	return append([]catalog.Game(nil), s.variants...), nil
}

type launchableFake struct {
	fakeService
	launchable map[protocol.System]bool
}

func (s *launchableFake) PlatformLaunchable(system protocol.System) bool {
	return s.launchable[system]
}

type collectionFake struct {
	fakeService
	last        catalog.Query
	page        catalog.Page
	collections map[string]libraryuser.Collection
	members     map[string]map[string]bool
}

func (s *collectionFake) QueryGames(_ context.Context, query catalog.Query) (catalog.Page, error) {
	s.last = query
	if s.page.Games != nil || s.page.NextCursor != "" {
		return s.page, nil
	}
	return catalog.Page{Games: append([]catalog.Game(nil), s.games...)}, nil
}

func (s *collectionFake) Platforms(context.Context) ([]catalog.PlatformInfo, error) {
	return nil, nil
}

func (s *collectionFake) Collections(context.Context) ([]libraryuser.Collection, error) {
	listed := make([]libraryuser.Collection, 0, len(s.collections))
	for _, item := range s.collections {
		listed = append(listed, item)
	}
	return listed, nil
}

func (s *collectionFake) UpsertCollection(_ context.Context, id, name string) (libraryuser.Collection, error) {
	if err := libraryuser.ValidateCollectionID(id); err != nil {
		return libraryuser.Collection{}, err
	}
	if name == "" {
		name = id
	}
	if err := libraryuser.ValidateCollectionName(name); err != nil {
		return libraryuser.Collection{}, err
	}
	if s.collections == nil {
		s.collections = map[string]libraryuser.Collection{}
	}
	item := s.collections[id]
	if item.CreatedAt == 0 {
		item.CreatedAt = 1
	}
	item.ID = id
	item.Name = name
	s.collections[id] = item
	return item, nil
}

func (s *collectionFake) DeleteCollection(_ context.Context, id string) error {
	if s.collections == nil {
		return libraryuser.ErrNotFound
	}
	if _, ok := s.collections[id]; !ok {
		return libraryuser.ErrNotFound
	}
	delete(s.collections, id)
	delete(s.members, id)
	return nil
}

func (s *collectionFake) SetCollectionMember(_ context.Context, collectionID, gameID string, member bool) error {
	if _, ok := s.collections[collectionID]; !ok {
		return libraryuser.ErrNotFound
	}
	if protocol.ValidateGameID(gameID) != nil {
		return libraryuser.ErrInvalid
	}
	if s.members == nil {
		s.members = map[string]map[string]bool{}
	}
	if s.members[collectionID] == nil {
		s.members[collectionID] = map[string]bool{}
	}
	if member {
		s.members[collectionID][gameID] = true
		return nil
	}
	delete(s.members[collectionID], gameID)
	return nil
}

func (s *collectionFake) GameCollectionIDs(_ context.Context, gameID string) ([]string, error) {
	ids := make([]string, 0)
	for collectionID, members := range s.members {
		if members[gameID] {
			ids = append(ids, collectionID)
		}
	}
	return ids, nil
}

func (s *collectionFake) CollectionIDsByGame(ctx context.Context, ids []string) (map[string][]string, error) {
	result := map[string][]string{}
	for _, id := range ids {
		owned, err := s.GameCollectionIDs(ctx, id)
		if err != nil {
			return nil, err
		}
		if len(owned) > 0 {
			result[id] = owned
		}
	}
	return result, nil
}

func TestCollectionsCRUDMirrorsFavoritesEmptyBody(t *testing.T) {
	service := &collectionFake{}
	handler := hostapi.New(service)
	created := serve(t, handler, http.MethodPut, "/api/v1/library/collections/weekend-queue?name=Weekend%20Queue")
	if created.Code != http.StatusOK || !strings.Contains(created.Body.String(), `"id":"weekend-queue"`) || !strings.Contains(created.Body.String(), `"name":"Weekend Queue"`) {
		t.Fatalf("create = %d %s", created.Code, created.Body.String())
	}
	listed := serve(t, handler, http.MethodGet, "/api/v1/library/collections")
	if listed.Code != http.StatusOK || !strings.Contains(listed.Body.String(), `"weekend-queue"`) {
		t.Fatalf("list = %d %s", listed.Code, listed.Body.String())
	}
	added := serve(t, handler, http.MethodPut, "/api/v1/library/collections/weekend-queue/snes-mario-test")
	if added.Code != http.StatusOK || !strings.Contains(added.Body.String(), `"member":true`) || !strings.Contains(added.Body.String(), `"id":"snes-mario-test"`) {
		t.Fatalf("add = %d %s", added.Code, added.Body.String())
	}
	removed := serve(t, handler, http.MethodDelete, "/api/v1/library/collections/weekend-queue/snes-mario-test")
	if removed.Code != http.StatusOK || !strings.Contains(removed.Body.String(), `"member":false`) {
		t.Fatalf("remove = %d %s", removed.Code, removed.Body.String())
	}
	renamed := serve(t, handler, http.MethodPut, "/api/v1/library/collections/weekend-queue?name=Saturday")
	if renamed.Code != http.StatusOK || !strings.Contains(renamed.Body.String(), `"name":"Saturday"`) {
		t.Fatalf("rename = %d %s", renamed.Code, renamed.Body.String())
	}
	deleted := serve(t, handler, http.MethodDelete, "/api/v1/library/collections/weekend-queue")
	if deleted.Code != http.StatusOK || !strings.Contains(deleted.Body.String(), `"id":"weekend-queue"`) {
		t.Fatalf("delete = %d %s", deleted.Code, deleted.Body.String())
	}
	missing := serve(t, handler, http.MethodDelete, "/api/v1/library/collections/weekend-queue")
	if missing.Code != http.StatusNotFound || !strings.Contains(missing.Body.String(), `"COLLECTION_NOT_FOUND"`) {
		t.Fatalf("missing = %d %s", missing.Code, missing.Body.String())
	}
	reserved := serve(t, handler, http.MethodPut, "/api/v1/library/collections/favorites")
	if reserved.Code != http.StatusBadRequest || !strings.Contains(reserved.Body.String(), `"BAD_REQUEST"`) {
		t.Fatalf("reserved = %d %s", reserved.Code, reserved.Body.String())
	}
}

func TestGamesListPassesCustomCollectionAndSmartKeys(t *testing.T) {
	service := &collectionFake{
		fakeService: fakeService{games: []catalog.Game{{
			ID: "snes-mario-test", Title: "Mario", System: protocol.SystemSNES,
			Kind: catalog.SourceKindRaw, State: catalog.SourceStateAvailable, RootOnline: true,
		}}},
		collections: map[string]libraryuser.Collection{"weekend-queue": {ID: "weekend-queue", Name: "Weekend Queue", CreatedAt: 1}},
		members:     map[string]map[string]bool{"weekend-queue": {"snes-mario-test": true}},
	}
	response := serve(t, hostapi.New(service), http.MethodGet, "/api/v1/games?collection=weekend-queue")
	if response.Code != http.StatusOK {
		t.Fatal(response.Body.String())
	}
	if service.last.Collection != "weekend-queue" {
		t.Fatalf("query = %#v", service.last)
	}
	if !strings.Contains(response.Body.String(), `"collections":["weekend-queue"]`) {
		t.Fatalf("membership missing: %s", response.Body.String())
	}
	response = serve(t, hostapi.New(service), http.MethodGet, "/api/v1/games?collection=favorites")
	if response.Code != http.StatusOK || service.last.Collection != "favorites" {
		t.Fatalf("favorites query = %#v status=%d %s", service.last, response.Code, response.Body.String())
	}
}

func TestCollectionMemberRejectsInvalidGameID(t *testing.T) {
	service := &collectionFake{
		collections: map[string]libraryuser.Collection{"weekend-queue": {ID: "weekend-queue", Name: "Weekend Queue", CreatedAt: 1}},
	}
	response := serve(t, hostapi.New(service), http.MethodPut, "/api/v1/library/collections/weekend-queue/NotAGame")
	if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), `"BAD_REQUEST"`) {
		t.Fatalf("status = %d %s", response.Code, response.Body.String())
	}
}

type settingsFake struct {
	fakeService
	mu         sync.Mutex
	settings   fogcast.LibraryConfig
	writeStart chan<- struct{}
	release    <-chan struct{}
}

func (s *settingsFake) LibrarySettings() fogcast.LibraryConfig {
	s.mu.Lock()
	defer s.mu.Unlock()
	return cloneLibraryConfig(s.settings)
}

func (s *settingsFake) SetLibrarySettings(_ context.Context, next fogcast.LibraryConfig) error {
	if s.writeStart != nil {
		s.writeStart <- struct{}{}
		<-s.release
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if next.Libraries == nil {
		next.Libraries = append([]catalog.Root(nil), s.settings.Libraries...)
	}
	if next.Targets == nil {
		next.Targets = append([]fogcast.TargetConfig(nil), s.settings.Targets...)
		if strings.TrimSpace(next.SelectedTarget) == "" {
			next.SelectedTarget = s.settings.SelectedTarget
		}
	}
	next.Targets = mergeFakeTargetAgents(s.settings.Targets, next.Targets)
	normalized, err := fogcast.NormalizeLibraryConfig(next)
	if err != nil {
		return &protocol.APIError{Code: protocol.CodeBadRequest, Message: "library settings request is invalid"}
	}
	s.settings = normalized
	return nil
}

func (s *settingsFake) PatchLibrarySettings(_ context.Context, patch fogcast.LibraryConfigPatch) error {
	if s.writeStart != nil && patch.AttractIdleSeconds != nil && patch.PreferredRegions != nil && patch.Libraries == nil && patch.Targets == nil && patch.SelectedTarget == nil {
		s.writeStart <- struct{}{}
		<-s.release
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.settings
	if patch.AttractIdleSeconds != nil {
		next.AttractIdleSeconds = *patch.AttractIdleSeconds
	}
	if patch.VideoProfile != nil {
		next.VideoProfile = *patch.VideoProfile
	}
	if patch.PreferredRegions != nil {
		next.PreferredRegions = append([]string(nil), *patch.PreferredRegions...)
	}
	if patch.Libraries != nil {
		next.Libraries = append([]catalog.Root(nil), (*patch.Libraries)...)
	}
	if patch.Targets != nil {
		next.Targets = mergeFakeTargetAgents(s.settings.Targets, *patch.Targets)
	}
	if patch.SelectedTarget != nil {
		next.SelectedTarget = *patch.SelectedTarget
	}
	normalized, err := fogcast.NormalizeLibraryConfig(next)
	if err != nil {
		return &protocol.APIError{Code: protocol.CodeBadRequest, Message: "library settings request is invalid"}
	}
	s.settings = normalized
	return nil
}

func cloneLibraryConfig(settings fogcast.LibraryConfig) fogcast.LibraryConfig {
	settings.PreferredRegions = append([]string(nil), settings.PreferredRegions...)
	settings.Libraries = append([]catalog.Root(nil), settings.Libraries...)
	settings.Targets = append([]fogcast.TargetConfig(nil), settings.Targets...)
	return settings
}

func mergeFakeTargetAgents(current, next []fogcast.TargetConfig) []fogcast.TargetConfig {
	agents := make(map[string]string, len(current))
	for _, target := range current {
		agents[target.Name] = target.Agent
	}
	merged := append([]fogcast.TargetConfig(nil), next...)
	for index := range merged {
		if !merged[index].AgentSet {
			name := merged[index].Name
			if merged[index].PreviousName != "" {
				name = merged[index].PreviousName
			}
			merged[index].Agent = agents[name]
		}
	}
	return merged
}

func TestLibrarySettingsTargetRenameCarriesOriginalNameWithoutAgentEcho(t *testing.T) {
	service := &settingsFake{settings: fogcast.LibraryConfig{
		AttractIdleSeconds: 60,
		PreferredRegions:   []string{"usa"},
		Targets:            []fogcast.TargetConfig{{Name: "dev", Enabled: true, Address: "http://192.0.2.10:8182", Agent: "stored-test-token"}},
		SelectedTarget:     "dev",
	}}
	response := serveBody(t, hostapi.New(service), http.MethodPut, "/api/v1/library/settings", `{"attract_idle_seconds":60,"preferred_regions":["usa"],"targets":[{"name":"den","original_name":"dev","address":"http://192.0.2.10:8182","enabled":true}],"selected_target":"den"}`)
	if response.Code != http.StatusOK {
		t.Fatalf("rename = %d %s", response.Code, response.Body.String())
	}
	if len(service.settings.Targets) != 1 || service.settings.Targets[0].Name != "den" || service.settings.Targets[0].Agent != "stored-test-token" {
		t.Fatalf("renamed target = %#v", service.settings.Targets)
	}
	if strings.Contains(response.Body.String(), "stored-test-token") || strings.Contains(response.Body.String(), `"agent"`) {
		t.Fatalf("rename response leaked agent: %s", response.Body.String())
	}
}

func TestLibrarySettingsGetPutPatchEmptyOrJSON(t *testing.T) {
	service := &settingsFake{settings: fogcast.LibraryConfig{
		AttractIdleSeconds: 60,
		PreferredRegions:   []string{"usa", "world"},
		Libraries:          []catalog.Root{{ID: "operator-snes-root", System: protocol.SystemSNES, Path: "/library/snes"}},
		Targets:            []fogcast.TargetConfig{{Name: "dev", Enabled: true, Address: "http://192.0.2.10:8182", Agent: "test-token"}},
		SelectedTarget:     "dev",
	}}
	handler := hostapi.New(service)
	got := serve(t, handler, http.MethodGet, "/api/v1/library/settings")
	if got.Code != http.StatusOK || !strings.Contains(got.Body.String(), `"attract_idle_seconds":60`) || !strings.Contains(got.Body.String(), `"usa"`) {
		t.Fatalf("get = %d %s", got.Code, got.Body.String())
	}
	if strings.Contains(got.Body.String(), "test-token") || strings.Contains(got.Body.String(), `"agent"`) || strings.Contains(got.Body.String(), "client_secret") || strings.Contains(got.Body.String(), "/api/v1/health") {
		t.Fatalf("get leaked secrets or health: %s", got.Body.String())
	}
	if !strings.Contains(got.Body.String(), `"selected_target":"dev"`) || !strings.Contains(got.Body.String(), `"agent_configured":true`) || !strings.Contains(got.Body.String(), `"label":"SNES"`) || !strings.Contains(got.Body.String(), `"id":"n64","label":"Nintendo 64"`) || !strings.Contains(got.Body.String(), `"id":"psx","label":"PlayStation"`) || !strings.Contains(got.Body.String(), `"id":"arcade","label":"Arcade"`) {
		t.Fatalf("get missing library/target settings: %s", got.Body.String())
	}

	emptyPut := serveBody(t, handler, http.MethodPut, "/api/v1/library/settings", "")
	if emptyPut.Code != http.StatusOK || service.settings.AttractIdleSeconds != 60 {
		t.Fatalf("empty put = %d %s settings=%+v", emptyPut.Code, emptyPut.Body.String(), service.settings)
	}

	replaced := serveBody(t, handler, http.MethodPut, "/api/v1/library/settings", `{"attract_idle_seconds":12,"preferred_regions":["japan","europe"]}`)
	if replaced.Code != http.StatusOK || service.settings.AttractIdleSeconds != 12 || strings.Join(service.settings.PreferredRegions, ",") != "japan,europe" {
		t.Fatalf("put = %d %s settings=%+v", replaced.Code, replaced.Body.String(), service.settings)
	}
	replaced = serveBody(t, handler, http.MethodPut, "/api/v1/library/settings", `{"attract_idle_seconds":12,"preferred_regions":["japan","europe"],"libraries":[{"id":"operator-snes-root","system":"snes","root":"/library/snes"},{"id":"nes-auto","system":"nes","root":"/library/nes"}],"targets":[{"name":"dev","address":"http://192.0.2.10:8182","enabled":true},{"name":"spare","address":"","agent":"","enabled":false}],"selected_target":"spare"}`)
	if replaced.Code != http.StatusOK || len(service.settings.Libraries) != 2 || len(service.settings.Targets) != 2 || service.settings.SelectedTarget != "spare" {
		t.Fatalf("extended put = %d %s settings=%+v", replaced.Code, replaced.Body.String(), service.settings)
	}
	if strings.Contains(replaced.Body.String(), "test-token") || strings.Contains(replaced.Body.String(), `"agent"`) {
		t.Fatalf("extended put leaked agent: %s", replaced.Body.String())
	}

	patched := serveBody(t, handler, http.MethodPatch, "/api/v1/library/settings", `{"attract_idle_seconds":8}`)
	if patched.Code != http.StatusOK || service.settings.AttractIdleSeconds != 8 || strings.Join(service.settings.PreferredRegions, ",") != "japan,europe" {
		t.Fatalf("patch = %d %s settings=%+v", patched.Code, patched.Body.String(), service.settings)
	}
	patchedRegions := serveBody(t, handler, http.MethodPatch, "/api/v1/library/settings", `{"preferred_regions":["usa"]}`)
	if patchedRegions.Code != http.StatusOK || service.settings.AttractIdleSeconds != 8 || strings.Join(service.settings.PreferredRegions, ",") != "usa" {
		t.Fatalf("regions patch = %d %s settings=%+v", patchedRegions.Code, patchedRegions.Body.String(), service.settings)
	}
	overflow := serveBody(t, handler, http.MethodPut, "/api/v1/library/settings", fmt.Sprintf(`{"attract_idle_seconds":%d,"preferred_regions":["usa"]}`, fogcast.MaxAttractIdleSeconds+1000))
	if overflow.Code != http.StatusOK || service.settings.AttractIdleSeconds != fogcast.MaxAttractIdleSeconds {
		t.Fatalf("overflow put = %d %s settings=%+v", overflow.Code, overflow.Body.String(), service.settings)
	}

	unknown := serveBody(t, handler, http.MethodPut, "/api/v1/library/settings", `{"attract_idle_seconds":12,"preferred_regions":["usa"],"token":"nope"}`)
	if unknown.Code != http.StatusBadRequest || !strings.Contains(unknown.Body.String(), `"BAD_REQUEST"`) {
		t.Fatalf("unknown field = %d %s", unknown.Code, unknown.Body.String())
	}
	negative := serveBody(t, handler, http.MethodPatch, "/api/v1/library/settings", `{"attract_idle_seconds":-1}`)
	if negative.Code != http.StatusBadRequest {
		t.Fatalf("negative = %d %s", negative.Code, negative.Body.String())
	}
	missing := serve(t, hostapi.New(&fakeService{}), http.MethodPut, "/api/v1/library/settings")
	if missing.Code != http.StatusNotFound || !strings.Contains(missing.Body.String(), `"SETTINGS_UNAVAILABLE"`) {
		t.Fatalf("missing writer = %d %s", missing.Code, missing.Body.String())
	}
	defaults := serve(t, hostapi.New(&fakeService{}), http.MethodGet, "/api/v1/library/settings")
	if defaults.Code != http.StatusOK || !strings.Contains(defaults.Body.String(), `"attract_idle_seconds":60`) {
		t.Fatalf("defaults = %d %s", defaults.Code, defaults.Body.String())
	}
}

func TestLibrarySettingsLegacyPutPreservesConcurrentExtendedUpdate(t *testing.T) {
	writeStart := make(chan struct{})
	release := make(chan struct{})
	service := &settingsFake{
		settings: fogcast.LibraryConfig{
			AttractIdleSeconds: 60,
			PreferredRegions:   []string{"usa"},
			Libraries:          []catalog.Root{{ID: "snes-old", System: protocol.SystemSNES, Path: "/library/old"}},
			Targets:            []fogcast.TargetConfig{{Name: "dev", Enabled: true, Address: "http://192.0.2.10:8182", Agent: "fixture-agent"}},
			SelectedTarget:     "dev",
		},
		writeStart: writeStart,
		release:    release,
	}
	handler := hostapi.New(service)
	responseDone := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		responseDone <- serveBody(t, handler, http.MethodPut, "/api/v1/library/settings", `{"attract_idle_seconds":12,"preferred_regions":["japan"]}`)
	}()
	<-writeStart

	updatedLibraries := []catalog.Root{{ID: "nes-new", System: protocol.SystemNES, Path: "/library/new"}}
	updatedTargets := []fogcast.TargetConfig{{Name: "spare", Enabled: false}}
	selectedTarget := "spare"
	updated := serveBody(t, handler, http.MethodPatch, "/api/v1/library/settings", `{"libraries":[{"id":"nes-new","system":"nes","root":"/library/new"}],"targets":[{"name":"spare","address":"","enabled":false}],"selected_target":"spare"}`)
	if updated.Code != http.StatusOK {
		t.Fatalf("concurrent patch = %d %s", updated.Code, updated.Body.String())
	}
	close(release)

	response := <-responseDone
	if response.Code != http.StatusOK {
		t.Fatalf("put = %d %s", response.Code, response.Body.String())
	}
	settings := service.LibrarySettings()
	if settings.AttractIdleSeconds != 12 || !reflect.DeepEqual(settings.PreferredRegions, []string{"japan"}) {
		t.Fatalf("legacy fields = %+v", settings)
	}
	if !reflect.DeepEqual(settings.Libraries, updatedLibraries) || !reflect.DeepEqual(settings.Targets, updatedTargets) || settings.SelectedTarget != selectedTarget {
		t.Fatalf("concurrent extended update reverted: %+v", settings)
	}
}

type editionPrefFake struct {
	fakeService
	prefs map[string]libraryuser.EditionPreference
}

func (s *editionPrefFake) SetEditionPreference(_ context.Context, query, platform, gameID string) (libraryuser.EditionPreference, error) {
	pref := libraryuser.EditionPreference{
		Query:    protocol.CanonicalEditionQuery(query),
		Platform: protocol.CanonicalEditionPlatform(platform),
		GameID:   gameID,
		ChosenAt: 42,
	}
	if pref.Query == "" {
		return libraryuser.EditionPreference{}, libraryuser.ErrInvalid
	}
	if protocol.ValidateGameID(gameID) != nil {
		return libraryuser.EditionPreference{}, libraryuser.ErrInvalid
	}
	if s.prefs == nil {
		s.prefs = map[string]libraryuser.EditionPreference{}
	}
	s.prefs[protocol.EditionKey(query, platform)] = pref
	return pref, nil
}

func (s *editionPrefFake) EditionPreferences(context.Context) ([]libraryuser.EditionPreference, error) {
	out := make([]libraryuser.EditionPreference, 0, len(s.prefs))
	for _, pref := range s.prefs {
		out = append(out, pref)
	}
	return out, nil
}

func TestEditionPreferenceSaveAndLoad(t *testing.T) {
	service := &editionPrefFake{}
	handler := hostapi.New(service)
	empty := serve(t, handler, http.MethodGet, "/api/v1/library/edition-preferences")
	if empty.Code != http.StatusOK || !strings.Contains(empty.Body.String(), `"preferences"`) {
		t.Fatalf("empty = %d %s", empty.Code, empty.Body.String())
	}
	saved := serveBody(t, handler, http.MethodPut, "/api/v1/library/edition-preferences", `{"query":"Super Mario Bros.","platform":"NES","game_id":"nes-smb-usa"}`)
	if saved.Code != http.StatusOK || !strings.Contains(saved.Body.String(), `"game_id":"nes-smb-usa"`) || !strings.Contains(saved.Body.String(), `"query":"super mario bros"`) {
		t.Fatalf("put = %d %s", saved.Code, saved.Body.String())
	}
	listed := serve(t, handler, http.MethodGet, "/api/v1/library/edition-preferences")
	if listed.Code != http.StatusOK || !strings.Contains(listed.Body.String(), `"nes-smb-usa"`) {
		t.Fatalf("list = %d %s", listed.Code, listed.Body.String())
	}
	bad := serveBody(t, handler, http.MethodPut, "/api/v1/library/edition-preferences", `{"query":"Mario","platform":"nes","game_id":"Not A Game"}`)
	if bad.Code != http.StatusBadRequest || !strings.Contains(bad.Body.String(), `"BAD_REQUEST"`) {
		t.Fatalf("invalid = %d %s", bad.Code, bad.Body.String())
	}
	missing := serveBody(t, hostapi.New(&fakeService{}), http.MethodPut, "/api/v1/library/edition-preferences", `{"query":"Mario","platform":"nes","game_id":"nes-smb-usa"}`)
	if missing.Code != http.StatusNotFound || !strings.Contains(missing.Body.String(), `"EDITION_PREFERENCE_UNAVAILABLE"`) {
		t.Fatalf("unavailable = %d %s", missing.Code, missing.Body.String())
	}
	plain := serve(t, hostapi.New(&fakeService{}), http.MethodGet, "/api/v1/library/edition-preferences")
	if plain.Code != http.StatusOK || !strings.Contains(plain.Body.String(), `"preferences"`) {
		t.Fatalf("plain get = %d %s", plain.Code, plain.Body.String())
	}
}

func serveBody(t *testing.T, handler http.Handler, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	request.Host = "127.0.0.1"
	if body != "" {
		request.Header.Set("Content-Type", "application/json")
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	return response
}

func TestCoreEntryKindFilterIsValidatedAndAcknowledged(t *testing.T) {
	service := &queryCaptureFake{}
	for _, kind := range []string{"machine", "title"} {
		response := serve(t, hostapi.New(service), http.MethodGet, "/api/v1/games?platform=fpga&core_entry_kind="+kind)
		if response.Code != http.StatusOK || service.last.CoreEntryKind != kind || !strings.Contains(response.Body.String(), `"core_entry_kind":"`+kind+`"`) {
			t.Fatalf("kind %s: code=%d query=%+v body=%s", kind, response.Code, service.last, response.Body.String())
		}
	}
	response := serve(t, hostapi.New(service), http.MethodGet, "/api/v1/games?core_entry_kind=unknown")
	if response.Code != http.StatusBadRequest {
		t.Fatalf("invalid kind: %d %s", response.Code, response.Body.String())
	}
	response = serve(t, hostapi.New(service), http.MethodGet, "/api/v1/games?core_entry_kind=machine&collection=recents")
	if response.Code != http.StatusBadRequest {
		t.Fatalf("collection must not claim unsupported filtering: %d %s", response.Code, response.Body.String())
	}
	response = serve(t, hostapi.New(&fakeService{}), http.MethodGet, "/api/v1/games?core_entry_kind=machine")
	if response.Code != http.StatusBadRequest {
		t.Fatalf("fallback must not claim filter support: %d %s", response.Code, response.Body.String())
	}
}

func TestGamesTakeMoreThanOnePlatform(t *testing.T) {
	service := &queryCaptureFake{}
	response := serve(t, hostapi.New(service), http.MethodGet, "/api/v1/games?platform=gb&platform=gbc")
	if response.Code != http.StatusOK || !slices.Equal(service.last.Platforms, []protocol.System{protocol.SystemGameBoy, protocol.SystemGameBoyColor}) {
		t.Fatalf("code=%d query=%+v body=%s", response.Code, service.last, response.Body.String())
	}
}

type filteredIdentityBatchService struct {
	queryCaptureFake
	entries  []catalog.CoreEntry
	ids      []string
	allCalls int
	batchErr error
}

func (s *filteredIdentityBatchService) CoreEntries(context.Context) ([]catalog.CoreEntry, error) {
	s.allCalls++
	return nil, errors.New("unbounded read must not run")
}
func (s *filteredIdentityBatchService) CoreEntriesByIDs(_ context.Context, ids []string) ([]catalog.CoreEntry, error) {
	s.ids = append([]string(nil), ids...)
	return s.entries, s.batchErr
}
func TestFilteredCoreIdentitiesUseBoundedBatchAndFailClosed(t *testing.T) {
	s := &filteredIdentityBatchService{
		queryCaptureFake: queryCaptureFake{page: catalog.Page{Games: []catalog.Game{
			{ID: "fpga-zx81-1", Title: "Z", System: catalog.CorePlatform, Kind: catalog.SourceKindCorePackage, State: catalog.SourceStateAvailable, RootOnline: true},
			{ID: "fpga-zx81-2", Title: "Z2", System: catalog.CorePlatform, Kind: catalog.SourceKindCorePackage, State: catalog.SourceStateAvailable, RootOnline: true},
		}}},
		entries: []catalog.CoreEntry{
			{GameID: "fpga-zx81-1", CoreID: "fes.zx81"},
			{GameID: "fpga-zx81-2", CoreID: "fes.zx81"},
		},
	}
	response := serve(t, hostapi.New(s), http.MethodGet, "/api/v1/games?platform=fpga&core_entry_kind=machine")
	if response.Code != http.StatusOK || s.allCalls != 0 || len(s.ids) != 2 || strings.Count(response.Body.String(), `"core_id":"fes.zx81"`) != 2 {
		t.Fatalf("status=%d all=%d ids=%v body=%s", response.Code, s.allCalls, s.ids, response.Body.String())
	}
	s.entries = s.entries[:1]
	response = serve(t, hostapi.New(s), http.MethodGet, "/api/v1/games?platform=fpga&core_entry_kind=machine")
	if response.Code != http.StatusInternalServerError {
		t.Fatalf("missing identity must fail closed: %d %s", response.Code, response.Body.String())
	}
	s.batchErr = errors.New("database unavailable")
	response = serve(t, hostapi.New(s), http.MethodGet, "/api/v1/games?platform=fpga&core_entry_kind=machine")
	if response.Code != http.StatusInternalServerError {
		t.Fatalf("batch failure must fail closed: %d %s", response.Code, response.Body.String())
	}
}

type boundedNDSPackageService struct {
	filteredIdentityBatchService
	pkgs     map[string]corepackage.Inspection
	pkgCalls []string
}

func (s *boundedNDSPackageService) CorePackage(_ context.Context, id string) (corepackage.Inspection, error) {
	s.pkgCalls = append(s.pkgCalls, id)
	insp, ok := s.pkgs[id]
	if !ok {
		return corepackage.Inspection{}, errors.New("not found")
	}
	return insp, nil
}

func TestFilteredCoreIdentitiesInspectOnlyReturnedPackagesForNDS(t *testing.T) {
	pkg := strings.Repeat("a", 64)
	d := corepackage.Descriptor{
		Format: 2, Core: corepackage.Core{ID: "org.custom-nds", Version: "1.0"},
		Target: corepackage.Target{Platform: "de25_nano", ProgrammingProfile: protocol.NDSProfile},
		ABI:    corepackage.Contract{ID: protocol.ComputerABIID, Major: 1},
		Interfaces: []corepackage.Interface{
			{ID: protocol.NDSLoaderInterface, Major: 1, Required: true},
			{ID: "fes.memory.hps-ddr", Major: 1, Required: true},
			{ID: "fes.fabric.de25-hps-window", Major: 1, Required: true},
			{ID: "fes.capture.de25-native", Major: 1},
		},
	}
	s := &boundedNDSPackageService{
		filteredIdentityBatchService: filteredIdentityBatchService{
			queryCaptureFake: queryCaptureFake{page: catalog.Page{Games: []catalog.Game{
				{ID: "ds-1", Title: "DS 1", System: catalog.CorePlatform, Kind: catalog.SourceKindCorePackage, State: catalog.SourceStateAvailable, RootOnline: true},
				{ID: "ds-2", Title: "DS 2", System: catalog.CorePlatform, Kind: catalog.SourceKindCorePackage, State: catalog.SourceStateAvailable, RootOnline: true},
			}}},
			entries: []catalog.CoreEntry{
				{GameID: "ds-1", CoreID: "org.custom-nds", PackageID: pkg},
				{GameID: "ds-2", CoreID: "org.custom-nds", PackageID: pkg},
			},
		},
		pkgs: map[string]corepackage.Inspection{pkg: {PackageID: pkg, Descriptor: d}},
	}
	resp := serve(t, hostapi.New(s), http.MethodGet, "/api/v1/games?platform=fpga&core_entry_kind=machine")
	if resp.Code != http.StatusOK || s.allCalls != 0 || len(s.pkgCalls) != 1 || s.pkgCalls[0] != pkg {
		t.Fatalf("status=%d all=%d pkgCalls=%v body=%s", resp.Code, s.allCalls, s.pkgCalls, resp.Body.String())
	}
	var page struct{ Games []hostclient.Game }
	if err := json.Unmarshal(resp.Body.Bytes(), &page); err != nil || len(page.Games) != 2 {
		t.Fatalf("decode err=%v body=%s", err, resp.Body.String())
	}
	for _, g := range page.Games {
		if g.LaunchBlock() != hostclient.LaunchBrowseOnly {
			t.Fatalf("expected alternate-ID DS entry browse-only: %+v", g)
		}
	}
}

// A scanned game names its file, so two copies of one game in two folders
// can be told apart; a core entry has no file.
func TestGamesListNamesAScannedGamesFile(t *testing.T) {
	service := &queryCaptureFake{page: catalog.Page{Games: []catalog.Game{
		{ID: "gb-pocket", Title: "Pocket", System: protocol.System("gb"), Kind: catalog.SourceKindRaw, RelativePath: "Handheld/Pocket (USA).gb", State: catalog.SourceStateAvailable, RootOnline: true},
		{ID: "core-zx81", Title: "ZX81", System: catalog.CorePlatform, Kind: catalog.SourceKindCorePackage, RelativePath: "core-zx81", State: catalog.SourceStateAvailable, RootOnline: true},
	}}}
	response := serve(t, hostapi.New(service), http.MethodGet, "/api/v1/games")
	if response.Code != http.StatusOK {
		t.Fatal(response.Body.String())
	}
	body := response.Body.String()
	if !strings.Contains(body, `"file_name":"Pocket (USA).gb"`) || strings.Count(body, `"file_name"`) != 1 {
		t.Fatalf("file names: %s", body)
	}
}
