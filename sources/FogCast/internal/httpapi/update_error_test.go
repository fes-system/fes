package httpapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"syscall"
	"testing"

	"github.com/fes-system/fes/sources/software/appliance/store"
	"github.com/fes-system/fes/sources/software/protocol"
)

func TestUpdateErrorDistinguishesInsufficientStorage(t *testing.T) {
	for _, err := range []error{
		appliance.ErrInsufficientStorage,
		syscall.ENOSPC,
		errors.Join(errors.New("copy"), syscall.ENOSPC),
	} {
		recorder := httptest.NewRecorder()
		updateError(recorder, err)
		if recorder.Code != http.StatusInsufficientStorage {
			t.Fatalf("%v: status %d body %s", err, recorder.Code, recorder.Body.String())
		}
		var envelope protocol.ErrorEnvelope
		if e := json.Unmarshal(recorder.Body.Bytes(), &envelope); e != nil {
			t.Fatal(e)
		}
		if envelope.Error.Code != "UPDATE_NO_SPACE" || envelope.Error.Message != "insufficient release storage" {
			t.Fatalf("%v: %+v", err, envelope.Error)
		}
	}
	recorder := httptest.NewRecorder()
	updateError(recorder, errors.New("image SHA-256 mismatch"))
	if recorder.Code != http.StatusUnprocessableEntity {
		t.Fatalf("invalid update status %d", recorder.Code)
	}
	var envelope protocol.ErrorEnvelope
	if e := json.Unmarshal(recorder.Body.Bytes(), &envelope); e != nil {
		t.Fatal(e)
	}
	if envelope.Error.Code != "UPDATE_INVALID" {
		t.Fatalf("code %s", envelope.Error.Code)
	}
	for _, tc := range []struct {
		err        error
		wantStatus int
		wantCode   protocol.ErrorCode
	}{
		{appliance.ErrImageNotFound, http.StatusNotFound, "UPDATE_NOT_FOUND"},
		{fmt.Errorf("%w (good)", appliance.ErrImageProtected), http.StatusConflict, "UPDATE_IMAGE_PROTECTED"},
		{appliance.ErrCorruptKeptImages, http.StatusUnprocessableEntity, "UPDATE_INVALID"},
	} {
		recorder := httptest.NewRecorder()
		updateError(recorder, tc.err)
		if recorder.Code != tc.wantStatus {
			t.Fatalf("%v: status %d want %d", tc.err, recorder.Code, tc.wantStatus)
		}
		var env protocol.ErrorEnvelope
		if e := json.Unmarshal(recorder.Body.Bytes(), &env); e != nil || env.Error.Code != tc.wantCode {
			t.Fatalf("%v: %s %v", tc.err, recorder.Body.String(), e)
		}
	}
}
