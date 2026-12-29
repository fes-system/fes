package hostapi_test

import (
	"context"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/fogcast"
	"github.com/fes-system/fes/sources/software/internal/hostapi"
)

type favoriteCopyAPIService struct {
	coreLibraryAPIService
	off         bool
	unavailable bool
}

func (s *favoriteCopyAPIService) FavoriteCopies(context.Context) (fogcast.FavoriteCopies, error) {
	if s.unavailable {
		return fogcast.FavoriteCopies{}, fogcast.ErrNetworkSharesUnavailable
	}
	return fogcast.FavoriteCopies{Enabled: !s.off, Games: 2, Bytes: 10, Problems: []fogcast.FavoriteCopyProblem{}}, nil
}

func (s *favoriteCopyAPIService) SetFavoriteCopies(ctx context.Context, enabled bool) (fogcast.FavoriteCopies, error) {
	s.off = !enabled
	return s.FavoriteCopies(ctx)
}

func (s *favoriteCopyAPIService) FavoriteCopy(context.Context, string) fogcast.FavoriteCopy {
	return fogcast.FavoriteCopy{State: fogcast.FavoriteCopyReady}
}

func TestFavoriteCopiesRoute(t *testing.T) {
	const path = "/api/v1/library/favorite-copies"
	s := &favoriteCopyAPIService{}
	handler := hostapi.New(s)
	if got := mediaRequest(handler, "GET", path, "", ""); got.Code != 200 || !strings.Contains(got.Body.String(), `"enabled":true,"games":2,"bytes":10,"problems":[]`) {
		t.Fatalf("GET = %d %s", got.Code, got.Body)
	}
	if got := mediaRequest(handler, "PUT", path, `{"enabled":false}`, "application/json"); got.Code != 200 || !s.off || !strings.Contains(got.Body.String(), `"enabled":false`) {
		t.Fatalf("PUT = %d %s", got.Code, got.Body)
	}
	if got := mediaRequest(handler, "PUT", path, `{}`, "application/json"); got.Code != 400 || !s.off {
		t.Fatalf("empty PUT = %d %s", got.Code, got.Body)
	}
	s.unavailable = true
	for _, handler := range []struct {
		name string
		code int
	}{{"shares unavailable", mediaRequest(handler, "GET", path, "", "").Code}, {"other host", mediaRequest(hostapi.New(&coreLibraryAPIService{}), "GET", path, "", "").Code}} {
		if handler.code != 501 {
			t.Fatalf("%s = %d", handler.name, handler.code)
		}
	}
}
