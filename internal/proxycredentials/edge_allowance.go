package proxycredentials

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"backend/internal/networksessions"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// EdgeAllowanceHandler exposes the shared reservation ledger to SNI nodes.
// The backend derives the subscription from an unambiguous active entitlement.
type EdgeAllowanceHandler struct{ Store Store }

func (h EdgeAllowanceHandler) Routes(action string) http.HandlerFunc {
	return h.routes(action, false)
}

func (h EdgeAllowanceHandler) RouteBandwidth(action string) http.HandlerFunc {
	return h.routes(action, true)
}

func (h EdgeAllowanceHandler) routes(action string, route bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		repository := networksessions.Repository{DB: h.Store.DB}
		agent, err := repository.AuthenticateAgent(r)
		if err != nil {
			respond(w, 401, map[string]string{"error": "access denied"})
			return
		}
		node := "sni:" + agent
		if route {
			node = "route:" + agent
		}
		var in struct {
			ID           uuid.UUID `json:"id"`
			AllocationID uuid.UUID `json:"allocation_id"`
			ClientIP     string    `json:"client_ip"`
			Bytes        int64     `json:"bytes"`
			Upload       int64     `json:"upload_bytes"`
			Download     int64     `json:"download_bytes"`
		}
		if !decodeUsage(w, r, &in) || in.ID == uuid.Nil {
			respond(w, 400, map[string]string{"error": "invalid allowance request"})
			return
		}
		if (route && action == "reserve") != (in.AllocationID != uuid.Nil) {
			respond(w, 400, map[string]string{"error": "invalid allocation binding"})
			return
		}
		switch action {
		case "reserve":
			var allowance Reservation
			allowance, err = h.Store.reserveEdge(r.Context(), node, in.ID, in.ClientIP, in.Bytes, in.AllocationID)
			if err == nil {
				respond(w, 201, allowance)
				return
			}
		case "activate":
			err = h.Store.Activate(r.Context(), node, in.ID)
		case "settle":
			err = h.Store.Settle(r.Context(), node, in.ID, in.Upload, in.Download)
		case "reconciled":
			var complete bool
			complete, err = h.Store.settlementReconciled(r.Context(), node, in.ID)
			if err == nil {
				respond(w, 200, map[string]bool{"reconciled": complete})
				return
			}
		default:
			http.NotFound(w, r)
			return
		}
		if err != nil {
			slog.DebugContext(r.Context(), "edge allowance rejected", "node", node, "operation", action, "no_match", errors.Is(err, pgx.ErrNoRows))
			respond(w, 409, map[string]string{"error": "allowance unavailable"})
			return
		}
		w.WriteHeader(204)
	}
}

func (s Store) reserveSNI(ctx context.Context, node string, id uuid.UUID, ip string, requested int64) (Reservation, error) {
	return s.reserveEdge(ctx, node, id, ip, requested, uuid.Nil)
}

// reserveEdge is the common entitlement-backed reservation path.
// Full Route callers must additionally validate their allocation before use.
func (s Store) reserveEdge(ctx context.Context, node string, id uuid.UUID, ip string, requested int64, allocation uuid.UUID) (Reservation, error) {
	var out Reservation
	var generation *int64
	var allocationID *uuid.UUID
	if strings.HasPrefix(node, "route:") != (allocation != uuid.Nil) {
		return out, errors.New("invalid route binding")
	}
	address, err := netip.ParseAddr(ip)
	if err != nil || address.Zone() != "" || requested <= 0 || requested > MaxReservationBytes || id == uuid.Nil {
		return out, errors.New("invalid edge allowance")
	}
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return out, err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1, 0))", id.String()); err != nil {
		return out, err
	}

	agentID:=strings.TrimPrefix(strings.TrimPrefix(node,"sni:"),"route:")
 var allowed bool
 err=tx.QueryRow(ctx,"SELECT NOT proxy_disabled AND network_node_synced('edge',id) FROM network_agent_health WHERE id=$1 FOR SHARE",agentID).Scan(&allowed)
 if err!=nil&&err!=pgx.ErrNoRows{return out,err}
 if err==nil&&!allowed{return out,errors.New("edge unavailable")}
 // LIMIT 2 preserves the ambiguity check while the outer query locks
	// only the account's subscription, which is also the Proxy mutex.
	var entitlement uuid.UUID
	var remaining int64
	err = tx.QueryRow(ctx, `WITH candidates AS (
		SELECT e.id,e.subscription_id FROM network_entitlements e
		WHERE e.client_ip=$1::inet AND e.status='active' AND network_live(e.last_activity_at) LIMIT 2
	)
	SELECT c.id,sub.id,sub.unlimited_bandwidth,GREATEST(sub.data_limit_bytes-sub.used_bytes,0),
		LEAST(sub.expires_at,clock_timestamp()+interval '60 seconds')
	FROM candidates c JOIN user_subscriptions sub ON sub.id=c.subscription_id
	JOIN users u ON u.id=sub.user_id
	WHERE (SELECT count(*) FROM candidates)=1 AND u.account_status='active'
	AND sub.status='active' AND sub.starts_at<=now() AND sub.expires_at>now()
	AND (sub.unlimited_bandwidth OR sub.used_bytes<sub.data_limit_bytes)
	FOR UPDATE OF sub`, address.Unmap().String()).Scan(&entitlement, &out.SubscriptionID, &out.Unlimited, &remaining, &out.ExpiresAt)
	if err != nil {
		return Reservation{}, err
	}
	// Route reservations must be tied to a live allocation owned by this node.
	// Keep the allocation lock until the reservation transaction completes.
	if allocation != uuid.Nil {
		var expiry time.Time
		var gen int64
		err = tx.QueryRow(ctx, `SELECT expires_at,generation FROM network_allocations
			WHERE id=$1 AND agent_id=$2 AND type='route' AND state='active'
			AND expires_at>clock_timestamp() FOR SHARE`, allocation, strings.TrimPrefix(node, "route:")).Scan(&expiry, &gen)
		if err != nil {
			return Reservation{}, err
		}
		allocationID = &allocation
		generation = &gen
		if expiry.Before(out.ExpiresAt) {
			out.ExpiresAt = expiry
		}
	}
	out.ID = id
	var hasExisting bool
	var same, usable bool
	err = tx.QueryRow(ctx, `SELECT node_id=$2 AND edge_entitlement_id=$3 AND requested_bytes=$4 AND route_allocation_id IS NOT DISTINCT FROM $5::uuid AND route_allocation_generation IS NOT DISTINCT FROM $6::bigint,
		settled_at IS NULL AND expires_at>clock_timestamp(),reserved_bytes,expires_at,unlimited
		FROM proxy_usage_reservations WHERE id=$1`, id, node, entitlement, requested, allocationID, generation).
		Scan(&same, &usable, &out.Bytes, &out.ExpiresAt, &out.Unlimited)
	if err == nil {
		hasExisting = true
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return Reservation{}, err
	}
	if hasExisting {
		if !same || !usable {
			return Reservation{}, errors.New("edge allowance unavailable")
		}
		return out, nil
	}
	out.Bytes, err = remainingAllowance(ctx, tx, out.SubscriptionID, out.Unlimited, requested, remaining)
	if err != nil {
		return Reservation{}, err
	}
	_, err = tx.Exec(ctx, `INSERT INTO proxy_usage_reservations
		(id,node_id,edge_entitlement_id,subscription_id,reserved_bytes,requested_bytes,expires_at,unlimited,activated,route_allocation_id,route_allocation_generation)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8,false,$9,$10)`, id, node, entitlement, out.SubscriptionID, out.Bytes, requested, out.ExpiresAt, out.Unlimited, allocationID, generation)
	if err != nil {
		return Reservation{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return Reservation{}, err
	}
	return out, nil
}
