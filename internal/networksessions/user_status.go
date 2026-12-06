package networksessions

import (
 "net/http"
 "time"

 "backend/internal/requestcontext"
)

type UserStatus struct {
 OnlineSessions int64 `json:"onlineSessions"`
 LastAdminDisconnectAt *time.Time `json:"lastAdminDisconnectAt"`
}

// UserStatusHandler exposes only aggregate presence and confirmed disconnect
// time for the authenticated account, never administrator command details.
func (r *Repository) UserStatusHandler(w http.ResponseWriter, req *http.Request) {
 w.Header().Set("Cache-Control", "no-store")
 userID, ok := requestcontext.UserID(req.Context())
 if !ok {
  http.Error(w, "authentication required", http.StatusUnauthorized)
  return
 }
 var status UserStatus
 err := r.DB.QueryRow(req.Context(), `
 SELECT
 (SELECT count(*) FROM network_sessions s
  WHERE s.user_id=$1 AND s.state='online'
  AND s.last_report_at >= now() - interval '45 seconds'
  AND EXISTS (
   SELECT 1 FROM network_entitlements e
   JOIN user_subscriptions sub ON sub.id=e.subscription_id AND sub.user_id=e.user_id
   WHERE e.user_id=s.user_id AND e.subscription_id=s.subscription_id
   AND e.client_ip=s.client_ip AND e.status='active'
   AND sub.status='active' AND sub.starts_at<=now() AND sub.expires_at>now()
   AND (sub.unlimited_bandwidth OR sub.used_bytes<sub.data_limit_bytes)
  )),
 (SELECT max(c.acknowledged_at) FROM network_disconnect_commands c
  JOIN network_sessions s ON s.id=c.network_session_id
  WHERE s.user_id=$1 AND c.state='succeeded')
 `, userID).Scan(&status.OnlineSessions, &status.LastAdminDisconnectAt)
 if err != nil {
  http.Error(w, "could not load session status", http.StatusInternalServerError)
  return
 }
 writeJSON(w, http.StatusOK, status)
}
