package networkentitlement

import (
	"context"
	"errors"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

type ipReservation struct {
	ID             uuid.UUID `json:"id"`
	UserID         uuid.UUID `json:"userId"`
	Email          string    `json:"email"`
	ClientIP       string    `json:"clientIp"`
	LastActivityAt time.Time `json:"lastActivityAt"`
}

func (h *Handler) AdminFindIPReservation(w http.ResponseWriter, r *http.Request) {
	query := strings.TrimSpace(r.URL.Query().Get("query"))
	if query == "" || len(query) > 254 {
		writeJSONError(w, http.StatusBadRequest, "enter a public IP, account email, or user ID")
		return
	}

	var ip, userID, email string
	if addr, err := netip.ParseAddr(query); err == nil && addr.Zone() == "" {
		ip = addr.Unmap().String()
	} else if id, err := uuid.Parse(query); err == nil {
		userID = id.String()
	} else {
		email = query
	}

	reservation, err := h.service.repository.findIPReservation(r.Context(), ip, userID, email)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "could not look up IP reservation")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, struct {
		Reservation *ipReservation `json:"reservation"`
	}{Reservation: reservation})
}

func (h *Handler) AdminReleaseIPReservation(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(chi.URLParam(r, "reservationID"))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid IP reservation ID")
		return
	}
	err = h.service.repository.releaseIPReservation(r.Context(), id)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		writeJSONError(w, http.StatusNotFound, "IP reservation is no longer active")
	case err != nil:
		writeJSONError(w, http.StatusInternalServerError, "could not release IP reservation")
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

func (r *Repository) findIPReservation(ctx context.Context, ip, userID, email string) (*ipReservation, error) {
	var reservation ipReservation
	err := r.db.QueryRow(ctx, `
		SELECT e.id, e.user_id, u.email, host(e.client_ip), e.last_activity_at
		FROM network_entitlements e
		JOIN users u ON u.id = e.user_id
		WHERE e.status = 'active'
		  AND (e.client_ip = NULLIF($1, '')::inet
		    OR e.user_id = NULLIF($2, '')::uuid
		    OR lower(u.email) = lower(NULLIF($3, '')))
		ORDER BY e.last_activity_at DESC, e.id
		LIMIT 1
	`, ip, userID, email).Scan(&reservation.ID, &reservation.UserID, &reservation.Email,
		&reservation.ClientIP, &reservation.LastActivityAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return &reservation, err
}

func (r *Repository) releaseIPReservation(ctx context.Context, id uuid.UUID) error {
	tx, err := r.db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var ip string
	err = tx.QueryRow(ctx, `SELECT host(client_ip) FROM network_entitlements
		WHERE id = $1 AND status = 'active'`, id).Scan(&ip)
	if err != nil {
		return err
	}
	// Share the IP lock with activation and usage attribution.
	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1, 0))", ip); err != nil {
		return err
	}
	result, err := tx.Exec(ctx, `UPDATE network_entitlements
		SET disconnect_reason='ADMIN_DISCONNECTED', status = 'revoked', revoked_at = statement_timestamp(), updated_at = statement_timestamp()
		WHERE id = $1 AND status = 'active'`, id)
	if err != nil {
		return err
	}
	if result.RowsAffected() == 0 {
		return pgx.ErrNoRows
	}
	return tx.Commit(ctx)
}
