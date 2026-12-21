package hostapi_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/internal/hostapi"
)

type cdMediaAPIService struct {
	coreMediaAPIService
	imported int64
}

func (s *cdMediaAPIService) ImportCdMedia(_ context.Context, _ int64, body io.Reader) (catalog.CoreMedia, bool, error) {
	n, _ := io.Copy(io.Discard, body)
	s.imported = n
	return catalog.CoreMedia{MediaID: strings.Repeat("d", 64), Size: n}, true, nil
}

func TestCdMediaImportRouteAndRoleSelection(t *testing.T) {
	s := &cdMediaAPIService{}
	handler := hostapi.New(s)
	image := strings.Repeat("z", 4096)
	out := mediaRequest(handler, "POST", "/api/v1/core-media/cd", image, "application/octet-stream")
	var value catalog.CoreMedia
	if out.Code != http.StatusCreated || json.Unmarshal(out.Body.Bytes(), &value) != nil || s.imported != 4096 {
		t.Fatalf("import %d %s", out.Code, out.Body)
	}
	if out := mediaRequest(handler, "POST", "/api/v1/core-media/cd", image[:2047], "application/octet-stream"); out.Code != 400 {
		t.Fatalf("below minimum: %d", out.Code)
	}
	pkg, media := strings.Repeat("a", 64), strings.Repeat("d", 64)
	selectBody := `{"unit":3,"expected_package_id":"` + pkg + `","expected_media_id":"","media_role":"cd","media_id":"` + media + `"}`
	if out := mediaRequest(handler, "PUT", "/api/v1/library/core-entries/descent/media", selectBody, "application/json"); out.Code != 200 {
		t.Fatalf("select cd %d %s", out.Code, out.Body)
	}
}
