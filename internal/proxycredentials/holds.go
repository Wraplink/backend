package proxycredentials

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/google/uuid"
)

// Expiry ends forwarding authority. It is never proof of a zero byte count.
const unresolved = "activated AND settled_at IS NULL AND expires_at <= now()"

type HoldPolicy struct {
	Age   time.Duration
	Count int
}

func LoadHoldPolicy() (HoldPolicy, error) {
	p := HoldPolicy{15 * time.Minute, 10}
	var err error
	if v, ok := os.LookupEnv("WRAPLINK_HOLD_ALERT_AGE"); ok {
		p.Age, err = time.ParseDuration(v)
		if err != nil || p.Age < time.Minute {
			return p, fmt.Errorf("WRAPLINK_HOLD_ALERT_AGE must be a duration of at least 1m")
		}
	}
	if v, ok := os.LookupEnv("WRAPLINK_HOLD_ALERT_COUNT"); ok {
		p.Count, err = strconv.Atoi(v)
		if err != nil || p.Count < 1 {
			return p, fmt.Errorf("WRAPLINK_HOLD_ALERT_COUNT must be positive")
		}
	}
	return p, nil
}

func (s Store) WatchHolds(ctx context.Context, p HoldPolicy) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		scan, cancel := context.WithTimeout(ctx, 10*time.Second)
		err := s.checkHolds(scan, p)
		cancel()
		if err != nil && ctx.Err() == nil {
			slog.Error("bandwidth hold monitor failed", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s Store) checkHolds(ctx context.Context, p HoldPolicy) error {
	var count int
	var age float64
	if err := s.DB.QueryRow(ctx, "SELECT count(*),coalesce(extract(epoch from now()-min(expires_at)),0) FROM proxy_usage_reservations WHERE "+unresolved).Scan(&count, &age); err != nil {
		return err
	}
	if count == 0 || (count < p.Count && age < p.Age.Seconds()) {
		return nil
	}
	slog.Warn("unresolved bandwidth reservations", "count", count, "oldest_overdue_seconds", int64(age))
	// A database-clock bucket deduplicates replicas and repeats while unresolved.
	payload, _ := json.Marshal(map[string]string{"text": fmt.Sprintf("WrapLink bandwidth alert · %d expired active holds, oldest %ds overdue. Inspect network usage holds before reconciliation.", count, int64(age))})
	_, err := s.DB.Exec(ctx, `INSERT INTO slack_outbox(event_key,event_type,payload)
 VALUES ('bandwidth.holds:'||floor(extract(epoch from now())/900)::text,'runtime.alert',$1)
 ON CONFLICT(event_key) DO NOTHING`, string(payload))
	return err
}

func (h *Handler) Holds(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	type hold struct {
		ID           uuid.UUID `json:"id"`
		Node         string    `json:"node"`
		Subscription uuid.UUID `json:"subscriptionId"`
		Reserved     int64     `json:"reservedBytes"`
		Unlimited    bool      `json:"unlimited"`
		Created      time.Time `json:"createdAt"`
		Expires      time.Time `json:"expiresAt"`
	}
	after := uuid.Nil
	if v := r.URL.Query().Get("after"); v != "" {
		var err error
		after, err = uuid.Parse(v)
		if err != nil {
			respond(w, 400, map[string]string{"error": "invalid cursor"})
			return
		}
	}
	rows, err := h.Store.DB.Query(r.Context(), `SELECT id,node_id,subscription_id,reserved_bytes,unlimited,created_at,expires_at
 FROM proxy_usage_reservations WHERE `+unresolved+` AND id>$1 ORDER BY id LIMIT 101`, after)
	if err != nil {
		http.Error(w, "holds unavailable", 503)
		return
	}
	defer rows.Close()
	items := make([]hold, 0, 100)
	next := ""
	for rows.Next() {
		if len(items) == 100 {
			next = items[99].ID.String()
			break
		}
		var v hold
		if err := rows.Scan(&v.ID, &v.Node, &v.Subscription, &v.Reserved, &v.Unlimited, &v.Created, &v.Expires); err != nil {
			http.Error(w, "holds unavailable", 503)
			return
		}
		items = append(items, v)
	}
	if rows.Err() != nil {
		http.Error(w, "holds unavailable", 503)
		return
	}
	respond(w, 200, map[string]any{"items": items, "next": next})
}
