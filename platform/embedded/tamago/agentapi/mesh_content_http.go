// SPDX-License-Identifier: GPL-3.0-or-later

package agentapi

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/fes-system/fes/sources/software/protocol"
)

type meshContentHandler struct {
	store                *MeshContentStore
	readOnly             bool
	allowUnauthenticated bool
	hasToken             bool
	tokenDigest          [32]byte
}

func newMeshContentMux(
	fallback http.Handler,
	store *MeshContentStore,
	readOnly bool,
	token string,
	allowUnauthenticated bool,
) http.Handler {
	h := &meshContentHandler{
		store:                store,
		readOnly:             readOnly,
		allowUnauthenticated: allowUnauthenticated,
		hasToken:             token != "",
		tokenDigest:          sha256.Sum256([]byte(token)),
	}
	mux := http.NewServeMux()
	mux.Handle("GET /v1/mesh/content/node", h.authenticate(http.HandlerFunc(h.handleNode)))
	mux.Handle("GET /v1/mesh/content/slot", h.authenticate(http.HandlerFunc(h.handleSlot)))
	mux.Handle("GET /v1/mesh/content/slots", h.authenticate(http.HandlerFunc(h.handleSlots)))
	mux.Handle("GET /v1/mesh/content/source", h.authenticate(http.HandlerFunc(h.handleSource)))
	if !readOnly {
		mux.Handle("POST /v1/mesh/content/pull", h.authenticate(http.HandlerFunc(h.handlePull)))
		mux.Handle("POST /v1/mesh/content/link", h.authenticate(http.HandlerFunc(h.handleLink)))
	}
	mux.Handle("/", fallback)
	return mux
}

func (h *meshContentHandler) authenticate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isBearerAuthorized(r, h.allowUnauthenticated, h.hasToken, h.tokenDigest) {
			writeProtocolError(w, http.StatusUnauthorized, &protocol.APIError{
				Code:    protocol.CodeUnauthorized,
				Message: "missing or incorrect bearer token",
			})
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (h *meshContentHandler) handleNode(w http.ResponseWriter, r *http.Request) {
	if r.URL.RawQuery != "" {
		writeProtocolBadRequest(w, "mesh node does not accept a query")
		return
	}
	abis, pkgs := h.store.Inventory()
	if abis == nil {
		abis = []MeshEligibleABI{}
	}
	writeJSON(w, http.StatusOK, struct {
		NodeID   string            `json:"node_id"`
		ABIs     []MeshEligibleABI `json:"abis"`
		Packages []string          `json:"packages,omitempty"`
	}{
		NodeID:   h.store.NodeID(),
		ABIs:     abis,
		Packages: pkgs,
	})
}

func (h *meshContentHandler) handleSlot(w http.ResponseWriter, r *http.Request) {
	id, ok := parseMeshQueryID(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, struct {
		State string `json:"state"`
	}{State: string(h.store.Slot(r.Context(), id))})
}

func (h *meshContentHandler) handleSlots(w http.ResponseWriter, r *http.Request) {
	raw := r.URL.Query()["id"]
	if len(raw) == 0 || len(raw) > MeshMaxSlotBatch || len(r.URL.Query()) != 1 {
		writeProtocolBadRequest(w, "mesh slots require one to 128 ids")
		return
	}
	type slotFact struct {
		ID         string `json:"id"`
		State      string `json:"state"`
		Advertises bool   `json:"advertises"`
	}
	out := make([]slotFact, 0, len(raw))
	for _, text := range raw {
		if r.Context().Err() != nil {
			return
		}
		id, err := ParseMeshContentID(text)
		if err != nil {
			writeProtocolBadRequest(w, "mesh content-id is invalid")
			return
		}
		state := h.store.Slot(r.Context(), id)
		switch state {
		case MeshStatePresent, MeshStateChecking, MeshStateMissing:
		default:
			state = MeshStateMissing
		}
		out = append(out, slotFact{
			ID:         id.String(),
			State:      string(state),
			Advertises: h.store.SourceAdvertises(id),
		})
	}
	writeJSON(w, http.StatusOK, struct {
		Slots []slotFact `json:"slots"`
	}{Slots: out})
}

func (h *meshContentHandler) handleSource(w http.ResponseWriter, r *http.Request) {
	id, ok := parseMeshQueryID(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, struct {
		Advertises bool `json:"advertises"`
	}{Advertises: h.store.SourceAdvertises(id)})
}

func (h *meshContentHandler) handlePull(w http.ResponseWriter, r *http.Request) {
	id, ok := parseMeshQueryID(w, r)
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1)
	body, err := io.ReadAll(r.Body)
	if err != nil || len(body) != 0 {
		writeProtocolBadRequest(w, "mesh pull does not accept a body")
		return
	}
	state, err := h.store.Pull(r.Context(), id)
	if err != nil {
		if r.Context().Err() != nil {
			return
		}
		if errors.Is(err, ErrMeshContentPullFailed) {
			writeProtocolError(w, http.StatusUnprocessableEntity, &protocol.APIError{
				Code:    "CONTENT_PULL_FAILED",
				Message: "required content pull failed",
			})
			return
		}
		writeProtocolError(w, http.StatusInternalServerError, &protocol.APIError{
			Code:    protocol.CodeInternal,
			Message: "mesh pull failed",
		})
		return
	}
	writeJSON(w, http.StatusOK, struct {
		State string `json:"state"`
	}{State: string(state)})
}

func (h *meshContentHandler) handleLink(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("name")
	if name == "" || len(r.URL.Query()) != 1 {
		writeProtocolBadRequest(w, "mesh link requires a name")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 512)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	var req struct {
		ContentID string `json:"content_id"`
	}
	if dec.Decode(&req) != nil || dec.Decode(&struct{}{}) != io.EOF {
		writeProtocolBadRequest(w, "mesh link body is invalid")
		return
	}
	id, err := ParseMeshContentID(req.ContentID)
	if err != nil {
		writeProtocolBadRequest(w, "mesh link content-id is invalid")
		return
	}
	if err := h.store.LinkExpansion(r.Context(), name, id); err != nil {
		writeProtocolError(w, http.StatusUnprocessableEntity, &protocol.APIError{
			Code:    "CONTENT_LINK_FAILED",
			Message: "mesh link failed",
		})
		return
	}
	writeJSON(w, http.StatusOK, struct {
		ContentID string `json:"content_id"`
	}{ContentID: id.String()})
}

func parseMeshQueryID(w http.ResponseWriter, r *http.Request) (MeshContentID, bool) {
	if len(r.URL.Query()) != 1 || r.URL.Query().Get("id") == "" {
		writeProtocolBadRequest(w, "mesh content requires one id")
		return MeshContentID{}, false
	}
	id, err := ParseMeshContentID(r.URL.Query().Get("id"))
	if err != nil {
		writeProtocolBadRequest(w, "mesh content-id is invalid")
		return MeshContentID{}, false
	}
	return id, true
}
