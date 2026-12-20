package hostapi_test

import (
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/internal/hostapi"
)

func TestCoreEntryMultiSlotCreateAndPerUnitRoutes(t *testing.T) {
	pkg := strings.Repeat("a", 64)
	hdd := strings.Repeat("1", 64)
	floppyA := strings.Repeat("2", 64)
	floppyB := strings.Repeat("3", 64)
	cd1 := strings.Repeat("4", 64)
	cd2 := strings.Repeat("5", 64)

	s := &coreMediaAPIService{}
	handler := hostapi.New(s)

	createBody := `{"title":"PC Multi","package_id":"` + pkg + `","media":[` +
		`{"unit":0,"role":"hard-disk","media_id":"` + hdd + `"},` +
		`{"unit":1,"role":"floppy","media_id":"` + floppyA + `"},` +
		`{"unit":2,"role":"floppy","media_id":"` + floppyB + `"},` +
		`{"unit":3,"role":"cd","media_id":"` + cd1 + `"}]}`
	out := mediaRequest(handler, http.MethodPost, "/api/v1/library/core-entries", createBody, "application/json")
	if out.Code != http.StatusCreated {
		t.Fatalf("create status=%d body=%s", out.Code, out.Body)
	}
	wantArgs := []string{"PC Multi", pkg, "0:hard-disk:" + hdd, "1:floppy:" + floppyA, "2:floppy:" + floppyB, "3:cd:" + cd1}
	if !reflect.DeepEqual(s.args, wantArgs) {
		t.Fatalf("create args=%v want=%v", s.args, wantArgs)
	}
	var created catalog.CoreEntry
	if err := json.Unmarshal(out.Body.Bytes(), &created); err != nil || len(created.Media) != 4 {
		t.Fatalf("created entry=%+v err=%v", created, err)
	}

	// Duplicate unit and out-of-range unit are rejected.
	for _, bad := range []string{
		`{"title":"Dup","package_id":"` + pkg + `","media":[{"unit":1,"role":"floppy","media_id":"` + floppyA + `"},{"unit":1,"role":"floppy","media_id":"` + floppyB + `"}]}`,
		`{"title":"Range","package_id":"` + pkg + `","media":[{"unit":8,"role":"blob","media_id":"` + floppyA + `"}]}`,
	} {
		s.calls = 0
		if resp := mediaRequest(handler, http.MethodPost, "/api/v1/library/core-entries", bad, "application/json"); resp.Code != http.StatusBadRequest || s.calls != 0 {
			t.Fatalf("bad create %s: status=%d calls=%d", bad, resp.Code, s.calls)
		}
	}

	// Every per-slot mutation route requires explicit unit (0..7).
	for _, tc := range []struct {
		route string
		body  string
	}{
		{"/media", `{"expected_package_id":"` + pkg + `","expected_media_id":"","media_role":"floppy","media_id":"` + floppyA + `"}`},
		{"/media", `{"unit":8,"expected_package_id":"` + pkg + `","expected_media_id":"","media_role":"floppy","media_id":"` + floppyA + `"}`},
		{"/media-name", `{"expected_package_id":"` + pkg + `","media_id":"` + cd1 + `","media_name":"CD1.ISO"}`},
		{"/media-name", `{"unit":8,"expected_package_id":"` + pkg + `","media_id":"` + cd1 + `","media_name":"CD1.ISO"}`},
		{"/media-set", `{"expected_package_id":"` + pkg + `","expected_media_id":"` + cd1 + `","expected_more_media":[],"more_media":[{"media_id":"` + cd2 + `","media_name":"CD2.ISO"}]}`},
		{"/media-set", `{"unit":8,"expected_package_id":"` + pkg + `","expected_media_id":"` + cd1 + `","expected_more_media":[],"more_media":[{"media_id":"` + cd2 + `","media_name":"CD2.ISO"}]}`},
	} {
		s.calls = 0
		if resp := mediaRequest(handler, http.MethodPut, "/api/v1/library/core-entries/pc-multi"+tc.route, tc.body, "application/json"); resp.Code != http.StatusBadRequest || s.calls != 0 {
			t.Fatalf("%s missing/bad unit %s: status=%d calls=%d", tc.route, tc.body, resp.Code, s.calls)
		}
	}

	// Explicit unit is forwarded faithfully to each handler.
	if resp := mediaRequest(handler, http.MethodPut, "/api/v1/library/core-entries/pc-multi/media",
		`{"unit":2,"expected_package_id":"`+pkg+`","expected_media_id":"","media_role":"floppy","media_id":"`+floppyB+`"}`, "application/json"); resp.Code != http.StatusOK || !reflect.DeepEqual(s.args, []string{"pc-multi", pkg, "2", "", "floppy", floppyB}) {
		t.Fatalf("PUT /media unit 2: code=%d args=%v body=%s", resp.Code, s.args, resp.Body)
	}
	if resp := mediaRequest(handler, http.MethodPut, "/api/v1/library/core-entries/pc-multi/media-name",
		`{"unit":3,"expected_package_id":"`+pkg+`","media_id":"`+cd1+`","media_name":"CD1.ISO"}`, "application/json"); resp.Code != http.StatusOK || !reflect.DeepEqual(s.args, []string{"pc-multi", pkg, "3", cd1, "CD1.ISO"}) {
		t.Fatalf("PUT /media-name unit 3: code=%d args=%v body=%s", resp.Code, s.args, resp.Body)
	}
	if resp := mediaRequest(handler, http.MethodPut, "/api/v1/library/core-entries/pc-multi/media-set",
		`{"unit":3,"expected_package_id":"`+pkg+`","expected_media_id":"`+cd1+`","expected_more_media":[],"more_media":[{"media_id":"`+cd2+`","media_name":"CD2.ISO"}]}`, "application/json"); resp.Code != http.StatusOK || !reflect.DeepEqual(s.args, []string{"pc-multi", pkg, "3", cd1, "", cd2 + "=CD2.ISO"}) {
		t.Fatalf("PUT /media-set unit 3: code=%d args=%v body=%s", resp.Code, s.args, resp.Body)
	}
}
