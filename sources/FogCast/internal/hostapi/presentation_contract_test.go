package hostapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/internal/hostapi"
	"github.com/fes-system/fes/sources/software/internal/metadata"
	"github.com/fes-system/fes/sources/software/librarymedia"
	"github.com/fes-system/fes/sources/software/protocol"
)

type overlayMediaService struct {
	*fakeService
	media librarymedia.GameMedia
}

func (s overlayMediaService) CoverHandle(context.Context, string) string {
	return s.media.Cover
}

func (s overlayMediaService) GameMedia(context.Context, string) (librarymedia.GameMedia, error) {
	return s.media, nil
}

type presentationWire struct {
	GameID       string `json:"game_id"`
	State        string `json:"state"`
	Presentation *struct {
		Summary string `json:"summary"`
		Year    string `json:"year"`
		Genre   string `json:"genre"`
		Studio  string `json:"studio"`
		Players string `json:"players"`
		Series  string `json:"series"`
	} `json:"presentation"`
	Attribution *struct {
		Provider string `json:"provider"`
		Label    string `json:"label"`
	} `json:"attribution"`
	Error *struct {
		Code string `json:"code"`
	} `json:"error"`
}

func TestPresentationWireUsesSeparateReadyDTOAndSafeOutcomeStates(t *testing.T) {
	service := &fakeService{game: catalog.Game{ID: "sonic", Title: "Sonic", System: protocol.SystemMegaDrive}}
	ready := presentationMetadata{result: metadata.Result{
		Outcome:      metadata.OutcomeExact,
		Presentation: metadata.Presentation{Summary: "summary", Year: "1991", Genre: "Platform", Studio: "SEGA", Players: "1"},
		Attribution:  metadata.Attribution{Provider: metadata.ProviderIGDB, Label: "Data from IGDB.com"},
	}}
	handler := hostapi.New(service, hostapi.WithMetadata(ready, metadata.StateReady))
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/v1/presentation/games/sonic", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("ready status = %d body=%s", response.Code, response.Body.String())
	}
	var wire presentationWire
	if err := json.Unmarshal(response.Body.Bytes(), &wire); err != nil {
		t.Fatal(err)
	}
	if wire.GameID != "sonic" || wire.State != "ready" || wire.Presentation == nil || wire.Presentation.Summary != "summary" || wire.Attribution == nil || wire.Attribution.Provider != "igdb" || wire.Attribution.Label != "Data from IGDB.com" || wire.Error != nil {
		t.Fatalf("ready wire = %#v body=%s", wire, response.Body.String())
	}

	for _, outcome := range []struct {
		name  string
		state metadata.Outcome
		want  string
	}{
		{name: "no match", state: metadata.OutcomeNoMatch, want: "no_match"},
		{name: "ambiguous", state: metadata.OutcomeAmbiguous, want: "ambiguous"},
	} {
		t.Run(outcome.name, func(t *testing.T) {
			handler := hostapi.New(service, hostapi.WithMetadata(presentationMetadata{result: metadata.Result{Outcome: outcome.state}}, metadata.StateReady))
			result := httptest.NewRecorder()
			handler.ServeHTTP(result, httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/v1/presentation/games/sonic", nil))
			if result.Code != http.StatusOK {
				t.Fatalf("status = %d body=%s", result.Code, result.Body.String())
			}
			var safe presentationWire
			if err := json.Unmarshal(result.Body.Bytes(), &safe); err != nil {
				t.Fatal(err)
			}
			if safe.GameID != "sonic" || safe.State != outcome.want || safe.Presentation != nil || safe.Attribution != nil || safe.Error != nil {
				t.Fatalf("safe wire = %#v body=%s", safe, result.Body.String())
			}
		})
	}
}

func TestPresentationWirePreservesAllEmptyReadyFieldsWithoutFallback(t *testing.T) {
	service := &fakeService{game: catalog.Game{ID: "sonic", Title: "Sonic", System: protocol.SystemMegaDrive}}
	handler := hostapi.New(service, hostapi.WithMetadata(presentationMetadata{result: metadata.Result{
		Outcome:      metadata.OutcomeExact,
		Presentation: metadata.Presentation{},
		Attribution:  metadata.Attribution{Provider: metadata.ProviderIGDB, Label: "Data from IGDB.com"},
	}}, metadata.StateReady))
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/v1/presentation/games/sonic", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("all-empty ready status = %d body=%s", response.Code, response.Body.String())
	}
	var wire presentationWire
	if err := json.Unmarshal(response.Body.Bytes(), &wire); err != nil {
		t.Fatal(err)
	}
	if wire.State != "ready" || wire.Presentation == nil || wire.Presentation.Summary != "" || wire.Presentation.Year != "" || wire.Presentation.Genre != "" || wire.Presentation.Studio != "" || wire.Presentation.Players != "" || wire.Attribution == nil || wire.Attribution.Label != "Data from IGDB.com" {
		t.Fatalf("all-empty ready wire = %#v body=%s", wire, response.Body.String())
	}
}

func TestPresentationWirePreservesIndependentReadyFieldsWhenOptionalTextIsEmpty(t *testing.T) {
	service := &fakeService{game: catalog.Game{ID: "sonic", Title: "Sonic", System: protocol.SystemMegaDrive}}
	for _, field := range []struct {
		name string
		set  func(*metadata.Presentation)
	}{
		{name: "summary", set: func(value *metadata.Presentation) { value.Summary = "" }},
		{name: "year", set: func(value *metadata.Presentation) { value.Year = "" }},
		{name: "genre", set: func(value *metadata.Presentation) { value.Genre = "" }},
		{name: "studio", set: func(value *metadata.Presentation) { value.Studio = "" }},
		{name: "players", set: func(value *metadata.Presentation) { value.Players = "" }},
		{name: "series", set: func(value *metadata.Presentation) { value.Series = "" }},
	} {
		t.Run(field.name, func(t *testing.T) {
			presentation := metadata.Presentation{Summary: "summary", Year: "1991", Genre: "genre", Studio: "studio", Players: "players", Series: "Sonic the Hedgehog"}
			field.set(&presentation)
			handler := hostapi.New(service, hostapi.WithMetadata(presentationMetadata{result: metadata.Result{
				Outcome: metadata.OutcomeExact, Presentation: presentation,
				Attribution: metadata.Attribution{Provider: metadata.ProviderIGDB, Label: "Data from IGDB.com"},
			}}, metadata.StateReady))
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/v1/presentation/games/sonic", nil))
			if response.Code != http.StatusOK {
				t.Fatalf("status = %d body=%s", response.Code, response.Body.String())
			}
			var wire presentationWire
			if err := json.Unmarshal(response.Body.Bytes(), &wire); err != nil {
				t.Fatal(err)
			}
			if wire.State != "ready" || wire.Presentation == nil || wire.Presentation.Summary != presentation.Summary || wire.Presentation.Year != presentation.Year || wire.Presentation.Genre != presentation.Genre || wire.Presentation.Studio != presentation.Studio || wire.Presentation.Players != presentation.Players || wire.Presentation.Series != presentation.Series {
				t.Fatalf("partial ready wire = %#v body=%s", wire, response.Body.String())
			}
		})
	}
}

func TestPresentationWireMapsProviderFailureToOfflineWithoutErrorPayload(t *testing.T) {
	service := &fakeService{game: catalog.Game{ID: "sonic", Title: "Sonic", System: protocol.SystemMegaDrive}}
	handler := hostapi.New(service, hostapi.WithMetadata(presentationMetadata{err: &metadata.OpError{Code: metadata.ErrUpstreamUnavailable}}, metadata.StateReady))
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/v1/presentation/games/sonic", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", response.Code, response.Body.String())
	}
	var wire presentationWire
	if err := json.Unmarshal(response.Body.Bytes(), &wire); err != nil {
		t.Fatal(err)
	}
	if wire.GameID != "sonic" || wire.State != "offline" || wire.Error != nil || wire.Presentation != nil || wire.Attribution != nil {
		t.Fatalf("offline wire = %#v body=%s", wire, response.Body.String())
	}
}

func TestPresentationOverlayRewritesOnlyOfflineWithLocalMedia(t *testing.T) {
	handle := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	base := overlayMediaService{
		fakeService: &fakeService{game: catalog.Game{ID: "sonic", Title: "Sonic", System: protocol.SystemMegaDrive}},
		media:       librarymedia.GameMedia{Cover: handle},
	}
	type overlayWire struct {
		GameID       string `json:"game_id"`
		State        string `json:"state"`
		Presentation *struct {
			CoverArtworkID string `json:"cover_artwork_id"`
		} `json:"presentation"`
		Attribution *struct {
			Provider string `json:"provider"`
			Label    string `json:"label"`
		} `json:"attribution"`
	}
	get := func(t *testing.T, handler http.Handler) overlayWire {
		t.Helper()
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/v1/presentation/games/sonic", nil))
		if response.Code != http.StatusOK {
			t.Fatalf("status = %d body=%s", response.Code, response.Body.String())
		}
		var wire overlayWire
		if err := json.Unmarshal(response.Body.Bytes(), &wire); err != nil {
			t.Fatal(err)
		}
		if wire.GameID != "sonic" || wire.Presentation == nil || wire.Presentation.CoverArtworkID != handle || wire.Attribution != nil {
			t.Fatalf("overlay wire = %#v body=%s", wire, response.Body.String())
		}
		return wire
	}

	t.Run("offline", func(t *testing.T) {
		handler := hostapi.New(base, hostapi.WithMetadata(presentationMetadata{err: &metadata.OpError{Code: metadata.ErrUpstreamUnavailable}}, metadata.StateReady))
		if wire := get(t, handler); wire.State != "ready" {
			t.Fatalf("offline overlay state = %q", wire.State)
		}
	})
	for _, tc := range []struct {
		name  string
		state metadata.ConfigState
		want  string
	}{
		{name: "disabled", state: metadata.StateDisabled, want: "disabled"},
		{name: "unconfigured", state: metadata.StateUnconfigured, want: "unconfigured"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			handler := hostapi.New(base, hostapi.WithMetadata(nil, tc.state))
			if wire := get(t, handler); wire.State != tc.want {
				t.Fatalf("%s overlay state = %q", tc.name, wire.State)
			}
		})
	}
	for _, tc := range []struct {
		name    string
		outcome metadata.Outcome
		want    string
	}{
		{name: "no_match", outcome: metadata.OutcomeNoMatch, want: "no_match"},
		{name: "ambiguous", outcome: metadata.OutcomeAmbiguous, want: "ambiguous"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			handler := hostapi.New(base, hostapi.WithMetadata(presentationMetadata{result: metadata.Result{Outcome: tc.outcome}}, metadata.StateReady))
			if wire := get(t, handler); wire.State != tc.want {
				t.Fatalf("%s overlay state = %q", tc.name, wire.State)
			}
		})
	}
}

func TestPresentationOverlayLogoWinsWhenPresentKeepsMetadataWhenMissing(t *testing.T) {
	metaLogo := strings.Repeat("aa", 32)
	localLogo := strings.Repeat("bb", 32)
	cover := strings.Repeat("cc", 32)
	type logoWire struct {
		State        string `json:"state"`
		Presentation *struct {
			CoverArtworkID string `json:"cover_artwork_id"`
			LogoID         string `json:"logo_id"`
		} `json:"presentation"`
	}
	get := func(t *testing.T, handler http.Handler) logoWire {
		t.Helper()
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/v1/presentation/games/sonic", nil))
		if response.Code != http.StatusOK {
			t.Fatalf("status = %d body=%s", response.Code, response.Body.String())
		}
		var wire logoWire
		if err := json.Unmarshal(response.Body.Bytes(), &wire); err != nil {
			t.Fatal(err)
		}
		if wire.Presentation == nil {
			t.Fatalf("missing presentation body=%s", response.Body.String())
		}
		return wire
	}
	meta := presentationMetadata{result: metadata.Result{
		Outcome: metadata.OutcomeExact,
		Presentation: metadata.Presentation{
			CoverArtworkID: cover,
			LogoArtworkID:  metaLogo,
			Year:           "1991",
			Genre:          "Platform",
		},
		Attribution: metadata.Attribution{Provider: metadata.ProviderLaunchBox, Label: "Data from LaunchBox Games Database"},
	}}

	t.Run("empty overlay keeps metadata logo", func(t *testing.T) {
		base := overlayMediaService{
			fakeService: &fakeService{game: catalog.Game{ID: "sonic", Title: "Sonic", System: protocol.SystemMegaDrive}},
			media:       librarymedia.GameMedia{Screenshot: []string{strings.Repeat("dd", 32)}},
		}
		handler := hostapi.New(base, hostapi.WithMetadata(meta, metadata.StateReady))
		wire := get(t, handler)
		if wire.Presentation.LogoID != metaLogo {
			t.Fatalf("logo = %q want metadata %q body state=%s", wire.Presentation.LogoID, metaLogo, wire.State)
		}
		if wire.Presentation.CoverArtworkID != cover {
			t.Fatalf("cover = %q", wire.Presentation.CoverArtworkID)
		}
	})
	t.Run("library logo wins", func(t *testing.T) {
		base := overlayMediaService{
			fakeService: &fakeService{game: catalog.Game{ID: "sonic", Title: "Sonic", System: protocol.SystemMegaDrive}},
			media:       librarymedia.GameMedia{Logo: localLogo},
		}
		handler := hostapi.New(base, hostapi.WithMetadata(meta, metadata.StateReady))
		wire := get(t, handler)
		if wire.Presentation.LogoID != localLogo {
			t.Fatalf("logo = %q want local %q", wire.Presentation.LogoID, localLogo)
		}
		if wire.Presentation.CoverArtworkID != cover {
			t.Fatalf("cover wiped = %q", wire.Presentation.CoverArtworkID)
		}
	})
	t.Run("logo-only overlay readies offline", func(t *testing.T) {
		base := overlayMediaService{
			fakeService: &fakeService{game: catalog.Game{ID: "sonic", Title: "Sonic", System: protocol.SystemMegaDrive}},
			media:       librarymedia.GameMedia{Logo: localLogo},
		}
		handler := hostapi.New(base, hostapi.WithMetadata(presentationMetadata{err: &metadata.OpError{Code: metadata.ErrUpstreamUnavailable}}, metadata.StateReady))
		wire := get(t, handler)
		if wire.State != "ready" || wire.Presentation.LogoID != localLogo {
			t.Fatalf("offline overlay state=%q logo=%q", wire.State, wire.Presentation.LogoID)
		}
	})
}

func TestPresentationOverlayMarqueeWinsWhenPresentKeepsMetadataWhenMissing(t *testing.T) {
	metaMarquee := strings.Repeat("aa", 32)
	localMarquee := strings.Repeat("bb", 32)
	cover := strings.Repeat("cc", 32)
	type marqueeWire struct {
		State        string `json:"state"`
		Presentation *struct {
			CoverArtworkID string `json:"cover_artwork_id"`
			MarqueeID      string `json:"marquee_id"`
		} `json:"presentation"`
	}
	get := func(t *testing.T, handler http.Handler) marqueeWire {
		t.Helper()
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/v1/presentation/games/sonic", nil))
		if response.Code != http.StatusOK {
			t.Fatalf("status = %d body=%s", response.Code, response.Body.String())
		}
		var wire marqueeWire
		if err := json.Unmarshal(response.Body.Bytes(), &wire); err != nil {
			t.Fatal(err)
		}
		if wire.Presentation == nil {
			t.Fatalf("missing presentation body=%s", response.Body.String())
		}
		return wire
	}
	meta := presentationMetadata{result: metadata.Result{
		Outcome: metadata.OutcomeExact,
		Presentation: metadata.Presentation{
			CoverArtworkID:   cover,
			MarqueeArtworkID: metaMarquee,
			Year:             "1991",
			Genre:            "Platform",
		},
		Attribution: metadata.Attribution{Provider: metadata.ProviderLaunchBox, Label: "Data from LaunchBox Games Database"},
	}}

	t.Run("empty overlay keeps metadata marquee", func(t *testing.T) {
		base := overlayMediaService{
			fakeService: &fakeService{game: catalog.Game{ID: "sonic", Title: "Sonic", System: protocol.SystemMegaDrive}},
			media:       librarymedia.GameMedia{Screenshot: []string{strings.Repeat("dd", 32)}},
		}
		handler := hostapi.New(base, hostapi.WithMetadata(meta, metadata.StateReady))
		wire := get(t, handler)
		if wire.Presentation.MarqueeID != metaMarquee {
			t.Fatalf("marquee = %q want metadata %q body state=%s", wire.Presentation.MarqueeID, metaMarquee, wire.State)
		}
		if wire.Presentation.CoverArtworkID != cover {
			t.Fatalf("cover = %q", wire.Presentation.CoverArtworkID)
		}
	})
	t.Run("library marquee wins", func(t *testing.T) {
		base := overlayMediaService{
			fakeService: &fakeService{game: catalog.Game{ID: "sonic", Title: "Sonic", System: protocol.SystemMegaDrive}},
			media:       librarymedia.GameMedia{Marquee: localMarquee},
		}
		handler := hostapi.New(base, hostapi.WithMetadata(meta, metadata.StateReady))
		wire := get(t, handler)
		if wire.Presentation.MarqueeID != localMarquee {
			t.Fatalf("marquee = %q want local %q", wire.Presentation.MarqueeID, localMarquee)
		}
		if wire.Presentation.CoverArtworkID != cover {
			t.Fatalf("cover wiped = %q", wire.Presentation.CoverArtworkID)
		}
	})
	t.Run("marquee-only overlay readies offline", func(t *testing.T) {
		base := overlayMediaService{
			fakeService: &fakeService{game: catalog.Game{ID: "sonic", Title: "Sonic", System: protocol.SystemMegaDrive}},
			media:       librarymedia.GameMedia{Marquee: localMarquee},
		}
		handler := hostapi.New(base, hostapi.WithMetadata(presentationMetadata{err: &metadata.OpError{Code: metadata.ErrUpstreamUnavailable}}, metadata.StateReady))
		wire := get(t, handler)
		if wire.State != "ready" || wire.Presentation.MarqueeID != localMarquee {
			t.Fatalf("offline overlay state=%q marquee=%q", wire.State, wire.Presentation.MarqueeID)
		}
	})
}

func TestPresentationOverlayBox3DWinsWhenPresentKeepsMetadataWhenMissing(t *testing.T) {
	metaBox := strings.Repeat("aa", 32)
	localBox := strings.Repeat("bb", 32)
	cover := strings.Repeat("cc", 32)
	type boxWire struct {
		State        string `json:"state"`
		Presentation *struct {
			CoverArtworkID string `json:"cover_artwork_id"`
			Box3DID        string `json:"box3d_id"`
		} `json:"presentation"`
	}
	get := func(t *testing.T, handler http.Handler) boxWire {
		t.Helper()
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/v1/presentation/games/sonic", nil))
		if response.Code != http.StatusOK {
			t.Fatalf("status = %d body=%s", response.Code, response.Body.String())
		}
		var wire boxWire
		if err := json.Unmarshal(response.Body.Bytes(), &wire); err != nil {
			t.Fatal(err)
		}
		if wire.Presentation == nil {
			t.Fatalf("missing presentation body=%s", response.Body.String())
		}
		return wire
	}
	meta := presentationMetadata{result: metadata.Result{
		Outcome: metadata.OutcomeExact,
		Presentation: metadata.Presentation{
			CoverArtworkID: cover,
			Box3DArtworkID: metaBox,
			Year:           "1991",
			Genre:          "Platform",
		},
		Attribution: metadata.Attribution{Provider: metadata.ProviderLaunchBox, Label: "Data from LaunchBox Games Database"},
	}}

	t.Run("empty overlay keeps metadata box3d", func(t *testing.T) {
		base := overlayMediaService{
			fakeService: &fakeService{game: catalog.Game{ID: "sonic", Title: "Sonic", System: protocol.SystemMegaDrive}},
			media:       librarymedia.GameMedia{Screenshot: []string{strings.Repeat("dd", 32)}},
		}
		handler := hostapi.New(base, hostapi.WithMetadata(meta, metadata.StateReady))
		wire := get(t, handler)
		if wire.Presentation.Box3DID != metaBox {
			t.Fatalf("box3d = %q want metadata %q body state=%s", wire.Presentation.Box3DID, metaBox, wire.State)
		}
		if wire.Presentation.CoverArtworkID != cover {
			t.Fatalf("cover = %q", wire.Presentation.CoverArtworkID)
		}
	})
	t.Run("library box3d wins", func(t *testing.T) {
		base := overlayMediaService{
			fakeService: &fakeService{game: catalog.Game{ID: "sonic", Title: "Sonic", System: protocol.SystemMegaDrive}},
			media:       librarymedia.GameMedia{Box3D: localBox},
		}
		handler := hostapi.New(base, hostapi.WithMetadata(meta, metadata.StateReady))
		wire := get(t, handler)
		if wire.Presentation.Box3DID != localBox {
			t.Fatalf("box3d = %q want local %q", wire.Presentation.Box3DID, localBox)
		}
		if wire.Presentation.CoverArtworkID != cover {
			t.Fatalf("cover wiped = %q", wire.Presentation.CoverArtworkID)
		}
	})
	t.Run("box3d-only overlay readies offline", func(t *testing.T) {
		base := overlayMediaService{
			fakeService: &fakeService{game: catalog.Game{ID: "sonic", Title: "Sonic", System: protocol.SystemMegaDrive}},
			media:       librarymedia.GameMedia{Box3D: localBox},
		}
		handler := hostapi.New(base, hostapi.WithMetadata(presentationMetadata{err: &metadata.OpError{Code: metadata.ErrUpstreamUnavailable}}, metadata.StateReady))
		wire := get(t, handler)
		if wire.State != "ready" || wire.Presentation.Box3DID != localBox {
			t.Fatalf("offline overlay state=%q box3d=%q", wire.State, wire.Presentation.Box3DID)
		}
	})
}

func TestPresentationOverlayExposesLibraryVideoHandle(t *testing.T) {
	video := strings.Repeat("ab", 32)
	cover := strings.Repeat("cc", 32)
	type videoWire struct {
		State        string `json:"state"`
		Presentation *struct {
			CoverArtworkID string `json:"cover_artwork_id"`
			VideoID        string `json:"video_id"`
		} `json:"presentation"`
	}
	base := overlayMediaService{
		fakeService: &fakeService{game: catalog.Game{ID: "sonic", Title: "Sonic", System: protocol.SystemMegaDrive}},
		media:       librarymedia.GameMedia{Cover: cover, Video: video},
	}
	handler := hostapi.New(base, hostapi.WithMetadata(presentationMetadata{result: metadata.Result{
		Outcome:      metadata.OutcomeExact,
		Presentation: metadata.Presentation{CoverArtworkID: cover, Year: "1991"},
	}}, metadata.StateReady))
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/v1/presentation/games/sonic", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", response.Code, response.Body.String())
	}
	var wire videoWire
	if err := json.Unmarshal(response.Body.Bytes(), &wire); err != nil {
		t.Fatal(err)
	}
	if wire.Presentation == nil || wire.Presentation.VideoID != video || wire.Presentation.CoverArtworkID != cover {
		t.Fatalf("video overlay %#v body=%s", wire.Presentation, response.Body.String())
	}
}

func TestPresentationWireDisabledAndUnconfiguredRemainSuccessfulFallbackStates(t *testing.T) {
	service := &fakeService{game: catalog.Game{ID: "sonic", Title: "Sonic", System: protocol.SystemMegaDrive}}
	for _, state := range []struct {
		name string
		cfg  metadata.ConfigState
		want string
	}{
		{name: "disabled", cfg: metadata.StateDisabled, want: "disabled"},
		{name: "unconfigured", cfg: metadata.StateUnconfigured, want: "unconfigured"},
	} {
		t.Run(state.name, func(t *testing.T) {
			handler := hostapi.New(service, hostapi.WithMetadata(nil, state.cfg))
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/v1/presentation/games/sonic", nil))
			if response.Code != http.StatusOK {
				t.Fatalf("status = %d body=%s", response.Code, response.Body.String())
			}
			var wire presentationWire
			if err := json.Unmarshal(response.Body.Bytes(), &wire); err != nil {
				t.Fatal(err)
			}
			if wire.GameID != "sonic" || wire.State != state.want || wire.Presentation != nil || wire.Attribution != nil || wire.Error != nil {
				t.Fatalf("fallback wire = %#v body=%s", wire, response.Body.String())
			}
		})
	}
}

func TestPresentationRouteRejectsBodiesAndBoundsUntrustedRuntimeFields(t *testing.T) {
	service := &fakeService{game: catalog.Game{ID: "sonic", Title: "Sonic", System: protocol.SystemMegaDrive}}
	result := metadata.Result{Outcome: metadata.OutcomeExact, Presentation: metadata.Presentation{
		Summary: string(bytes.Repeat([]byte{'x'}, 241)), Year: "1991", Genre: "genre", Studio: "studio", Players: "1",
	}, Attribution: metadata.Attribution{Provider: metadata.ProviderIGDB, Label: "Data from IGDB.com"}}
	handler := hostapi.New(service, hostapi.WithMetadata(presentationMetadata{result: result}, metadata.StateReady))
	request := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/v1/presentation/games/sonic", bytes.NewBufferString("poison"))
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusBadRequest {
		t.Fatalf("body status = %d body=%s", response.Code, response.Body.String())
	}

	request = httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/v1/presentation/games/sonic", nil)
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK || bytes.Contains(response.Body.Bytes(), bytes.Repeat([]byte{'x'}, 241)) {
		t.Fatalf("bounded status/body = %d %s", response.Code, response.Body.String())
	}
}

func TestArtworkRouteInvalidOrMissingObjectIsGenericNotFound(t *testing.T) {
	handler := hostapi.New(&fakeService{}, hostapi.WithMetadata(presentationMetadata{err: fmt.Errorf("private artwork failure")}, metadata.StateReady))
	for _, path := range []string{
		"/api/v1/presentation/artwork/ABC",
		"/api/v1/presentation/artwork/0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
	} {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "http://127.0.0.1"+path, nil))
		if response.Code != http.StatusNotFound || !bytes.Contains(response.Body.Bytes(), []byte("ARTWORK_UNAVAILABLE")) {
			t.Fatalf("%s response = %d %s", path, response.Code, response.Body.String())
		}
	}
	content := []byte("sanitized-image")
	runtime := presentationMetadata{artwork: metadata.Artwork{MIME: "image/png", Size: int64(len(content)), Reader: io.NopCloser(bytes.NewReader(content))}}
	response := httptest.NewRecorder()
	hostapi.New(&fakeService{}, hostapi.WithMetadata(runtime, metadata.StateReady)).ServeHTTP(response, httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/v1/presentation/artwork/0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef", nil))
	if response.Code != http.StatusOK || response.Header().Get("Cache-Control") != "no-store" || response.Header().Get("Content-Security-Policy") != "default-src 'none'; sandbox" {
		t.Fatalf("artwork headers/status = %d %v", response.Code, response.Header())
	}
}

var _ context.Context
