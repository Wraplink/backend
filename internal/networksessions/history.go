package networksessions

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"

	"backend/internal/requestcontext"
)

const observationInterval = 30 * time.Second

// Record one observation for the entire database per slot. The marker and
// positive counts commit together so missing rows imply zero only for slots
// whose observation succeeded.
func (r *Repository) recordObservation(ctx context.Context) error {
	_, err := r.DB.Exec(ctx, `
		WITH observation AS (
			INSERT INTO network_session_observations(observed_at)
			VALUES (date_bin('30 seconds', now(), TIMESTAMPTZ 'epoch'))
			ON CONFLICT DO NOTHING
			RETURNING observed_at
		)
		INSERT INTO network_session_observation_counts(user_id, observed_at, online_sessions)
		SELECT s.user_id, o.observed_at, count(*)
		FROM observation o CROSS JOIN network_sessions s
		WHERE `+activeSessionPredicate+`
		GROUP BY s.user_id, o.observed_at
	`)
	return err
}

func (r *Repository) RunObservations(ctx context.Context, logger *slog.Logger) {
	ticker := time.NewTicker(observationInterval)
	defer ticker.Stop()
	var nextCleanup time.Time
	for ctx.Err() == nil {
		runCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		// Lock only the expired candidates. A concurrent traffic update either
		// wins the row lock or sees the revoked state and cannot resurrect it.
		if _, err := r.DB.Exec(runCtx, `WITH expired AS (
            SELECT id FROM network_entitlements
            WHERE status='active' AND NOT network_live(last_activity_at)
            ORDER BY last_activity_at LIMIT 500 FOR UPDATE SKIP LOCKED
        ) UPDATE network_entitlements e SET status='revoked', revoked_at=now(),
            updated_at=now(), disconnect_reason='IDLE_TIMEOUT'
            FROM expired WHERE e.id=expired.id`); err != nil && ctx.Err() == nil {
			logger.Warn("network inactivity cleanup failed", "error", err)
		}
		if err := r.recordObservation(runCtx); err != nil && ctx.Err() == nil {
			logger.Warn("network session observation failed", "error", err)
		}
		cancel()

		if time.Now().After(nextCleanup) && ctx.Err() == nil {
			cleanupCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			_, err := r.DB.Exec(cleanupCtx, `DELETE FROM network_session_observations WHERE observed_at IN (
				SELECT observed_at FROM network_session_observations
				WHERE observed_at < now() - interval '31 days' ORDER BY observed_at LIMIT 120
			)`)
			cancel()
			if err != nil && ctx.Err() == nil {
				logger.Warn("network session observation cleanup failed", "error", err)
			} else {
				nextCleanup = time.Now().Add(10 * time.Minute)
			}
		}

		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

type historyRange struct {
	bucketSeconds int
	bucketCount   int
}

var historyRanges = map[string]historyRange{
	"24h": {300, 288},
	"7d":  {3600, 168},
	"30d": {14400, 180},
}

type historyPoint struct {
	At           time.Time `json:"at"`
	Count        *int64    `json:"count"`
	Observations int64     `json:"observations"`
}

type sessionHistory struct {
	Points        []historyPoint `json:"points"`
	Peak          *int64         `json:"peak"`
	Average       *float64       `json:"average"`
	BucketSeconds int            `json:"bucketSeconds"`
}

func (r *Repository) userHistory(ctx context.Context, userID uuid.UUID, period historyRange) (sessionHistory, error) {
	out := sessionHistory{Points: make([]historyPoint, 0, period.bucketCount), BucketSeconds: period.bucketSeconds}
	rows, err := r.DB.Query(ctx, `
		WITH params AS (
			SELECT make_interval(secs => $2::int) AS step,
				date_bin('30 seconds', now(), TIMESTAMPTZ 'epoch') + interval '30 seconds' AS stop
		), bounds AS (
			SELECT step, stop, stop - step * $3::int AS start FROM params
		), counts AS (
			SELECT date_bin(b.step, o.observed_at, b.start) AS bucket,
				COALESCE(c.online_sessions, 0) AS sessions
			FROM bounds b JOIN network_session_observations o ON o.observed_at >= b.start AND o.observed_at < b.stop
			LEFT JOIN network_session_observation_counts c ON c.observed_at = o.observed_at AND c.user_id = $1
		), buckets AS (
			SELECT bucket, max(sessions) AS peak, count(*) AS observations FROM counts GROUP BY bucket
		), stats AS (
			SELECT max(sessions) AS peak, avg(sessions)::float8 AS average FROM counts
		)
		SELECT point, buckets.peak, COALESCE(buckets.observations, 0), stats.peak, stats.average
		FROM bounds b CROSS JOIN LATERAL generate_series(b.start, b.stop - b.step, b.step) point
		CROSS JOIN stats LEFT JOIN buckets ON buckets.bucket = point
		ORDER BY point
	`, userID, period.bucketSeconds, period.bucketCount)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var point historyPoint
		if err := rows.Scan(&point.At, &point.Count, &point.Observations, &out.Peak, &out.Average); err != nil {
			return out, err
		}
		point.At = point.At.UTC()
		out.Points = append(out.Points, point)
	}
	return out, rows.Err()
}

func (r *Repository) UserHistoryHandler(w http.ResponseWriter, req *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	userID, ok := requestcontext.UserID(req.Context())
	if !ok {
		http.Error(w, "authentication required", http.StatusUnauthorized)
		return
	}
	selected := req.URL.Query().Get("range")
	if selected == "" {
		selected = "24h"
	}
	period, ok := historyRanges[selected]
	if !ok {
		http.Error(w, "invalid session history range", http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(req.Context(), 2*time.Second)
	defer cancel()
	history, err := r.userHistory(ctx, userID, period)
	if err != nil {
		http.Error(w, "could not load session history", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, history)
}
