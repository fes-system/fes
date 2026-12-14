package hostapi_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/internal/hostapi"
)

func TestUIHandlerReturnsMinimalStatusHTML(t *testing.T) {
	response := httptest.NewRecorder()
	hostapi.UIHandler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
	}
	if got := response.Header().Get("Content-Type"); got != "text/html; charset=utf-8" {
		t.Fatalf("content type = %q", got)
	}
	if got := response.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("cache control = %q", got)
	}
	body := response.Body.String()
	if body != hostapi.UIHTMLForTest() {
		t.Fatalf("handler body did not match UIHTMLForTest()")
	}
	for _, token := range []string{"FogCast", "Tenfoot", "/api/v1/health", "/api/v1/status"} {
		if !strings.Contains(body, token) {
			t.Fatalf("minimal status HTML missing %q", token)
		}
	}
	for _, forbidden := range []string{"<script", "{{"} {
		if strings.Contains(body, forbidden) {
			t.Fatalf("minimal status HTML contains unexpected %q", forbidden)
		}
	}
}
