package networkentitlement

import (
	"context"
	"net/http"
	"net/netip"
	"strings"
	"unicode/utf8"

	"backend/internal/requestcontext"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

func (h *Handler) GetSavedIPs(w http.ResponseWriter, r *http.Request) {
	userID, ok := requestcontext.UserID(r.Context())
	if !ok {
		writeJSONError(w, http.StatusUnauthorized, "authentication required")
		return
	}
	networks, err := h.service.repository.getSavedNetworks(r.Context(), userID)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "could not load saved IPs")
		return
	}
	ips := make([]string, 0, len(networks))
	for _, network := range networks {
		ips = append(ips, network.IP)
	}
	result := struct {
		IPs        []string `json:"ips"`
		DetectedIP string   `json:"detectedIp,omitempty"`
		Networks []savedNetwork `json:"networks"`
	}{IPs: ips, Networks: networks}
	if ip := h.trustedProxy.ClientIP(r); isPublicIP(ip) {
		result.DetectedIP = ip.String()
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, result)
}

func (h *Handler) DeleteSavedIP(w http.ResponseWriter, r *http.Request) {
	userID, ok := requestcontext.UserID(r.Context())
	if !ok {
		writeJSONError(w, http.StatusUnauthorized, "authentication required")
		return
	}
	addr, err := netip.ParseAddr(r.URL.Query().Get("clientIp"))
	if err != nil || addr.Zone() != "" {
		writeJSONError(w, http.StatusBadRequest, "invalid IP address")
		return
	}
	if err := h.service.repository.deleteSavedIP(r.Context(), userID, addr.Unmap().String()); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "could not delete saved IP")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (r *Repository) getSavedIPs(ctx context.Context, userID uuid.UUID) ([]string, error) {
	rows, err := r.db.Query(ctx, `SELECT host(client_ip) FROM network_saved_ips
		WHERE user_id = $1 ORDER BY last_used_at DESC, client_ip`, userID)
	if err != nil {
		return nil, err
	}
	ips, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if ips == nil {
		ips = []string{}
	}
	return ips, err
}

func (r *Repository) deleteSavedIP(ctx context.Context, userID uuid.UUID, ip string) error {
	_, err := r.db.Exec(ctx, "DELETE FROM network_saved_ips WHERE user_id = $1 AND client_ip = $2::inet", userID, ip)
	return err
}

type savedNetwork struct {
	IP string `json:"ip"`
	Name string `json:"name"`
	Description string `json:"description"`
}

func (r *Repository) getSavedNetworks(ctx context.Context, userID uuid.UUID) ([]savedNetwork, error) {
	rows, err := r.db.Query(ctx, `SELECT host(client_ip), name, description FROM network_saved_ips
		WHERE user_id = $1 ORDER BY last_used_at DESC, client_ip`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	networks := make([]savedNetwork, 0)
	for rows.Next() {
		var network savedNetwork
		if err := rows.Scan(&network.IP, &network.Name, &network.Description); err != nil {
			return nil, err
		}
		networks = append(networks, network)
	}
	return networks, rows.Err()
}

func (h *Handler) UpdateSavedIP(w http.ResponseWriter, r *http.Request) {
	userID, ok := requestcontext.UserID(r.Context())
	if !ok {
		writeJSONError(w, http.StatusUnauthorized, "authentication required")
		return
	}
	var input struct {
		IP string `json:"ip"`
		Name *string `json:"name"`
		Description *string `json:"description"`
	}
	if !decodeApprovalRequest(w, r, &input) {
		return
	}
	addr, err := netip.ParseAddr(strings.TrimSpace(input.IP))
	if err != nil || addr.Zone() != "" || (input.Name == nil && input.Description == nil) {
		writeJSONError(w, http.StatusBadRequest, "invalid saved network update")
		return
	}
	for _, field := range []struct { value *string; limit int }{{input.Name, 50}, {input.Description, 200}} {
		if field.value != nil {
			*field.value = strings.TrimSpace(*field.value)
			if utf8.RuneCountInString(*field.value) > field.limit || strings.ContainsRune(*field.value, 0) {
				writeJSONError(w, http.StatusBadRequest, "invalid saved network metadata")
				return
			}
		}
	}
	tag, err := h.service.repository.db.Exec(r.Context(), `UPDATE network_saved_ips
		SET name = COALESCE($3::text, name), description = COALESCE($4::text, description)
		WHERE user_id = $1 AND client_ip = $2::inet`, userID, addr.Unmap().String(), input.Name, input.Description)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "could not update saved network")
		return
	}
	if tag.RowsAffected() == 0 {
		writeJSONError(w, http.StatusNotFound, "saved network not found")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
