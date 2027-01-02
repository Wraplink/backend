package dnsregistry

import (
	"backend/internal/nodestatus"
	"encoding/json"
	"net/http"
	"os"
	"time"

	"backend/internal/networksessions"
)

const sharedLeaseDuration = 30 * time.Second

func (h *Handler) sharedAgent(w http.ResponseWriter, r *http.Request) (string, bool) {
	if !h.Enabled() || h.db == nil {
		writeJSONError(w, 503, "allocation service unavailable")
		return "", false
	}
	repo := &networksessions.Repository{DB: h.db}
	id, err := repo.AuthenticateAgent(r)
	if err != nil {
		writeJSONError(w, 401, "invalid agent credentials")
		return "", false
	}
	return id, true
}

func requireEdgeQuota(w http.ResponseWriter, r *http.Request) bool {
	if os.Getenv("WRAPLINK_REQUIRE_SHARED_EDGE_QUOTA") != "true" || r.Header.Get("X-WrapLink-Edge-Quota") == "v1" {
		return true
	}
	writeJSONError(w, http.StatusUpgradeRequired, "shared edge quota capability required")
	return false
}

func (h *Handler) SharedAllocationPoll(w http.ResponseWriter, r *http.Request) {
	if !requireEdgeQuota(w, r) {
		return
	}
	id, ok := h.sharedAgent(w, r)
	if !ok {
		return
	}
	var req struct {
		SNI   int `json:"sni_available"`
		Route int `json:"route_available"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req) != nil || req.SNI < 0 || req.Route < 0 {
		writeJSONError(w, 400, "invalid poll")
		return
	}
	leases, err := PollAllocations(r.Context(), h.db, id, req.SNI, req.Route, sharedLeaseDuration)
	if err != nil {
		writeJSONError(w, 503, "allocation poll unavailable")
		return
	}
	writeJSON(w, 200, map[string]any{"leases": leases})
}

func (h *Handler) SharedAllocationHeartbeat(w http.ResponseWriter, r *http.Request) {
	if !requireEdgeQuota(w, r) {
		return
	}
	id, ok := h.sharedAgent(w, r)
	if !ok {
		return
	}
	var req struct {
		LeaseIDs []string `json:"lease_ids"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024*1024)).Decode(&req) != nil || len(req.LeaseIDs) > 20000 {
		writeJSONError(w, 400, "invalid heartbeat")
		return
	}
	release, err := RenewAllocations(r.Context(), h.db, id, req.LeaseIDs, sharedLeaseDuration)
	if err != nil {
		writeJSONError(w, 503, "allocation heartbeat unavailable")
		return
	}
	disabled, version, err := nodestatus.Exchange(r, h.db, "edge", id)
	if err != nil {
		writeJSONError(w, 503, "node state unavailable")
		return
	}
	writeJSON(w, 200, map[string]any{"release_lease_ids": release, "disabled": disabled, "version": version})
}

func (h *Handler) SharedAllocationReport(w http.ResponseWriter, r *http.Request) {
	if !requireEdgeQuota(w, r) {
		return
	}
	id, ok := h.sharedAgent(w, r)
	if !ok {
		return
	}
	var req struct {
		LeaseID     string `json:"lease_id"`
		Success     *bool  `json:"success"`
		Address     string `json:"address"`
		AddressIPv6 string `json:"address_ipv6"`
		SNI         string `json:"sni"`
		RouteID     string `json:"route_id"`
		Generation  int64  `json:"generation"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 16384)).Decode(&req) != nil || req.Success == nil || req.LeaseID == "" {
		writeJSONError(w, 400, "invalid report")
		return
	}
	var err error
	if *req.Success {
		err = ActivateAllocation(r.Context(), h.db, AllocationActivation{LeaseID: req.LeaseID, AgentID: id, Address: req.Address, AddressIPv6: req.AddressIPv6, SNI: req.SNI, RouteID: req.RouteID, Generation: req.Generation}, sharedLeaseDuration)
	} else {
		err = FailAllocation(r.Context(), h.db, id, req.LeaseID, req.Generation)
	}
	if err != nil {
		writeJSONError(w, 409, "allocation report rejected")
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}
