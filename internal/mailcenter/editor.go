package mailcenter

import (
	"encoding/json"
	"github.com/google/uuid"
	"net/http"
	"strings"
)

// Keep discovery and grant validation consistent with SectionMiddleware("mail_center").
const eligibleAdmin = `u.account_status='active' AND (
 EXISTS (SELECT FROM access_admins a WHERE a.user_id=u.id) OR
 EXISTS (SELECT FROM admin_section_permissions p WHERE p.user_id=u.id AND p.permission='mail_center'))`

func invalidField(w http.ResponseWriter, code string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusBadRequest)
	json.NewEncoder(w).Encode(map[string]string{"code": code})
}

func (h *Handler) administrators(w http.ResponseWriter, r *http.Request) {
	var q struct{ Search string }
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048)).Decode(&q) != nil || len(q.Search) > 512 {
		invalidField(w, "invalid_search")
		return
	}
	var result json.RawMessage
	err := h.db.QueryRow(r.Context(), `SELECT coalesce(json_agg(m),'[]') FROM (
 SELECT u.id,u.full_name AS name,u.email FROM users u WHERE `+eligibleAdmin+`
 AND (strpos(lower(u.full_name),lower($1))>0 OR strpos(lower(u.email),lower($1))>0)
 ORDER BY lower(u.full_name),u.id LIMIT 25) m`, strings.TrimSpace(q.Search)).Scan(&result)
	if err != nil {
		fail(w)
		return
	}
	respond(w, result)
}

func (h *Handler) validate(a *account) string {
	if !addressRE.MatchString(a.Address) || strings.Contains(a.Address, "..") || strings.Contains(a.Address, ".@") {
		return "invalid_address"
	}
	if !h.allowed(a.Address) {
		return "unsupported_address"
	}
	if strings.ContainsAny(a.Name, "\r\n\x00") {
		return "invalid_name"
	}
	if a.Quota <= 0 || a.Quota > 1<<53-1 {
		return "invalid_quota"
	}
	if a.Forward != "" && (!addressRE.MatchString(a.Forward) || a.Forward == a.Address) {
		return "invalid_forward"
	}
	seen := map[string]bool{a.Address: true}
	for _, alias := range a.Aliases {
		if !addressRE.MatchString(alias) || !h.allowed(alias) || strings.Contains(alias, "..") || strings.Contains(alias, ".@") {
			return "invalid_alias"
		}
		if seen[alias] {
			return "duplicate_alias"
		}
		seen[alias] = true
	}
	users := map[uuid.UUID]bool{}
	for i, g := range a.Grants {
		id, err := uuid.Parse(g.User)
		if err != nil || id == uuid.Nil {
			return "invalid_admin"
		}
		if users[id] {
			return "duplicate_admin"
		}
		users[id] = true
		a.Grants[i].User = id.String()
	}
	return ""
}
