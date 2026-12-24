package payments

import (
	"backend/internal/requestcontext"
	"encoding/json"
	"errors"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"io"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
)

func (h *Handler) requireAccessAdmin(w http.ResponseWriter, r *http.Request) (uuid.UUID, bool) {
	actor, ok := requestcontext.UserID(r.Context())
	if !ok {
		writeJSONError(w, 401, "authentication required")
		return uuid.Nil, false
	}
	var allowed bool
	if err := h.service.repository.db.QueryRow(r.Context(), "SELECT EXISTS(SELECT 1 FROM access_admins WHERE user_id=$1)", actor).Scan(&allowed); err != nil {
		writeJSONError(w, 500, "authorization unavailable")
		return uuid.Nil, false
	}
	if !allowed {
		writeJSONError(w, 403, "access administrator required")
		return uuid.Nil, false
	}
	return actor, true
}

const (
	PermissionUsers              = "users"
	PermissionOrders             = "orders"
	PermissionPaymentMethods     = "payment_methods"
	PermissionPlans              = "plans"
	PermissionStarterPlans       = "starter_plans"
	PermissionSupport            = "support"
	PermissionContactMessages    = "contact_messages"
	PermissionNetworkMonitor     = "network_monitor"
	PermissionNetworkManage      = "network_manage"
	PermissionDomainPolicies     = "domain_policies"
	PermissionAuthentication     = "authentication"
	PermissionEmailNotifications = "email_notifications"
)

// Keep the catalog in sidebar order. Financial bundles live in their own tables.
var sectionPermissions = []string{
	"dashboard_view",
	PermissionUsers, PermissionAuthentication, "auth_view", "auth_update",
	PermissionOrders, "receipts_view", "receipts_decide", "wallet_decide",
	PermissionPlans, "plans_view", "plans_save", "plans_retire",
	PermissionStarterPlans, "starter_view", "starter_create", "starter_update",
	PermissionNetworkMonitor, PermissionNetworkManage, "usage_reconcile",
	"sessions_view", "sessions_disconnect", "dns_view", "dns_clear",
	"nodes_delete", "ip_release", "lifecycle_manage",
	"proxy_view", "proxy_update", "proxy_revoke", "blocked_manage",
	PermissionDomainPolicies, "domains_view", "domains_save", "domains_delete", "protection_view", "protection_manage",
	PermissionSupport, "tickets_view", "tickets_reply", "tickets_status",
	PermissionContactMessages, "contacts_view", "contacts_update",
	"mail_center", "mail_manage", "mail_delete",
	PermissionEmailNotifications, "email_view", "email_settings", "email_test", "email_publish", "email_message",
	"currencies_view", "currencies_manage", "rates_manage", "tax_manage", "fees_manage", "financial_reports_view",
	PermissionPaymentMethods, "methods_view", "methods_update", "cards_create", "cards_update",
	"discounts_view", "discounts_create", "discounts_disable", "discounts_email",
}

// AdminCapabilities reports only the authenticated caller's effective permissions.
func (h *Handler) AdminCapabilities(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	sections := h.effectivePermissions(w, r)
	if sections != nil {
		writeJSON(w, 200, map[string]any{"permissions": sections})
	}
}

func (h *Handler) effectivePermissions(w http.ResponseWriter, r *http.Request) []string {
	id, ok := requestcontext.UserID(r.Context())
	if !ok {
		writeJSONError(w, 401, "authentication required")
		return nil
	}
	var access, review, discount bool
	var sections []string
	if err := h.service.repository.db.QueryRow(r.Context(), `SELECT
  EXISTS(SELECT 1 FROM access_admins WHERE user_id=$1),
  EXISTS(SELECT 1 FROM payment_review_admins WHERE user_id=$1),
  EXISTS(SELECT 1 FROM discount_admins WHERE user_id=$1),
  ARRAY(SELECT permission FROM admin_section_permissions WHERE user_id=$1 ORDER BY permission)`, id).
		Scan(&access, &review, &discount, &sections); err != nil {
		writeJSONError(w, 500, "authorization unavailable")
		return nil
	}
	if access {
		for _, key := range sectionPermissions {
			if financialRole(key) == "" && !slices.Contains(sections, key) {
				sections = append(sections, key)
			}
		}
		sections = append(sections, "access")
	}
	if review {
		sections = append(sections, "payment_review")
	}
	if discount {
		sections = append(sections, "discount_admin")
	}
	sections = expandSections(sections)
	if os.Getenv("MAIL_CENTER_ENABLED") != "true" {
		sections = slices.DeleteFunc(sections, func(p string) bool { return p == "mail_center" || p == "mail_manage" || p == "mail_delete" })
	}
	if len(sections) > 0 && !slices.Contains(sections, "dashboard_view") {
		sections = append(sections, "dashboard_view")
	}
	return append([]string{}, sections...)
}

func (h *Handler) requireSection(w http.ResponseWriter, r *http.Request, permissions ...string) bool {
	id, ok := requestcontext.UserID(r.Context())
	if !ok {
		writeJSONError(w, 401, "authentication required")
		return false
	}
	allowAccess := slices.ContainsFunc(permissions, func(key string) bool { return financialRole(key) == "" })
	permissions = grantSources(permissions)
	var allowed bool
	err := h.service.repository.db.QueryRow(r.Context(), `SELECT
  ($3 AND EXISTS(SELECT 1 FROM access_admins WHERE user_id=$1))
  OR EXISTS(SELECT 1 FROM admin_section_permissions WHERE user_id=$1
    AND permission=ANY($2))`, id, permissions, allowAccess).Scan(&allowed)
	if err != nil {
		writeJSONError(w, 500, "authorization unavailable")
		return false
	}
	if !allowed {
		writeJSONError(w, 403, "administrator section permission required")
	}
	return allowed
}

func (h *Handler) AccessAdminMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := h.requireAccessAdmin(w, r); ok {
			next.ServeHTTP(w, r)
		}
	})
}

func (h *Handler) SectionMiddleware(permissions ...string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if h.requireSection(w, r, permissions...) {
				next.ServeHTTP(w, r)
			}
		})
	}
}

func (h *Handler) ListAdminPermissions(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireAccessAdmin(w, r); !ok {
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	var target *uuid.UUID
	if raw := r.URL.Query().Get("userId"); raw != "" {
		id, err := uuid.Parse(raw)
		if err != nil || id == uuid.Nil {
			writeJSONError(w, 400, "invalid user ID")
			return
		}
		target = &id
	}
	q := r.URL.Query()
	scope := q.Get("scope")
	search := strings.TrimSpace(q.Get("search"))
	limit, offset := 500, 0
	if scope != "" {
		if target != nil || (scope != "admins" && scope != "eligible") || len([]rune(search)) > 254 {
			writeJSONError(w, 400, "invalid directory filter")
			return
		}
		page := 1
		if q.Has("page") {
			n, err := strconv.ParseInt(q.Get("page"), 10, 32)
			if err != nil || n < 1 {
				writeJSONError(w, 400, "invalid page")
				return
			}
			page = int(n)
		}
		limit = adminPageLimit(r)
		offset = (page - 1) * limit
	}
	rows, err := h.service.repository.db.Query(r.Context(), `SELECT u.id,u.email,u.full_name,
 EXISTS(SELECT 1 FROM payment_review_admins p WHERE p.user_id=u.id),
 EXISTS(SELECT 1 FROM discount_admins d WHERE d.user_id=u.id),
 ARRAY(SELECT permission FROM admin_section_permissions a WHERE a.user_id=u.id ORDER BY permission)
 FROM users u WHERE u.account_status <> 'deleted' AND NOT EXISTS (SELECT FROM access_admins a WHERE a.user_id=u.id)
 AND ($1::uuid=u.id OR ($1 IS NULL AND (
 EXISTS(SELECT 1 FROM payment_review_admins p WHERE p.user_id=u.id)
 OR EXISTS(SELECT 1 FROM discount_admins d WHERE d.user_id=u.id)
 OR EXISTS(SELECT 1 FROM admin_section_permissions a WHERE a.user_id=u.id)
 ) <> $2::boolean))
 AND (NOT $2 OR (u.account_status='active' AND u.email_verified))
 AND ($3::text='' OR strpos(lower(u.email),lower($3))>0 OR strpos(lower(u.full_name),lower($3))>0)
 ORDER BY u.email,u.id LIMIT $4 OFFSET $5`, target, scope == "eligible", search, limit+1, offset)
	if err != nil {
		writeJSONError(w, 500, "database error")
		return
	}
	defer rows.Close()
	result := make([]map[string]any, 0)
	for rows.Next() {
		var id uuid.UUID
		var email, name string
		var reviewer, discount bool
		var sections []string
		if err = rows.Scan(&id, &email, &name, &reviewer, &discount, &sections); err != nil {
			writeJSONError(w, 500, "database error")
			return
		}
		result = append(result, map[string]any{"userId": id, "email": email, "name": name, "paymentReview": reviewer, "discountAdmin": discount, "sections": sections})
	}
	if rows.Err() != nil {
		writeJSONError(w, 500, "database error")
		return
	}
	writeJSON(w, 200, map[string]any{"users": result[:min(limit, len(result))], "hasMore": len(result) > limit})
}

func (h *Handler) UpdateAdminPermission(w http.ResponseWriter, r *http.Request) {
	actor, ok := h.requireAccessAdmin(w, r)
	if !ok {
		return
	}
	target, err := uuid.Parse(chi.URLParam(r, "userID"))
	if err != nil {
		writeJSONError(w, 400, "invalid user ID")
		return
	}
	permission := chi.URLParam(r, "permission")
	var body struct {
		Enabled  *bool    `json:"enabled"`
		Expected []string `json:"expected"`
		Assigned []string `json:"assigned"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192))
	decoder.DisallowUnknownFields()
	batch := permission == ""
	if decoder.Decode(&body) != nil || decoder.Decode(new(any)) != io.EOF || (batch && (body.Expected == nil || body.Assigned == nil || body.Enabled != nil)) || (!batch && (body.Enabled == nil || body.Assigned != nil || body.Expected != nil)) {
		writeJSONError(w, 400, "invalid permission request")
		return
	}
	valid := append(slices.Clone(sectionPermissions), "payment_review", "discount_admin")
	requested := []string{permission}
	if batch {
		requested = append(slices.Clone(body.Assigned), body.Expected...)
	}
	for _, id := range requested {
		if !slices.Contains(valid, id) {
			writeJSONError(w, 400, "invalid permission")
			return
		}
	}
	tx, err := h.service.repository.db.Begin(r.Context())
	if err != nil {
		writeJSONError(w, 500, "database error")
		return
	}
	defer tx.Rollback(r.Context())
	// Serialize grants and revocations for the same account, including the audit writes.
	err = tx.QueryRow(r.Context(), "SELECT id FROM users WHERE id=$1 FOR UPDATE", target).Scan(&target)
	if errors.Is(err, pgx.ErrNoRows) {
		writeJSONError(w, 404, "user not found")
		return
	}
	if err != nil {
		writeJSONError(w, 500, "database error")
		return
	}
	var protected bool
	if err = tx.QueryRow(r.Context(), "SELECT EXISTS(SELECT 1 FROM access_admins WHERE user_id=$1) OR EXISTS(SELECT 1 FROM users WHERE id=$1 AND account_status='deleted')", target).Scan(&protected); err != nil {
		writeJSONError(w, 500, "authorization unavailable")
		return
	}
	if protected || target == actor || target == uuid.Nil {
		writeJSONError(w, 403, "protected account")
		return
	}
	changes := map[string]bool{}
	if batch {
		var current []string
		err = tx.QueryRow(r.Context(), `SELECT ARRAY(SELECT permission FROM admin_section_permissions WHERE user_id=$1
 UNION ALL SELECT 'payment_review' FROM payment_review_admins WHERE user_id=$1
 UNION ALL SELECT 'discount_admin' FROM discount_admins WHERE user_id=$1)`, target).Scan(&current)
		if err != nil {
			writeJSONError(w, 500, "database error")
			return
		}
		slices.Sort(current)
		slices.Sort(body.Expected)
		if !slices.Equal(current, body.Expected) {
			writeJSONError(w, 409, "assignments changed")
			return
		}
		for _, id := range valid {
			if enabled := slices.Contains(body.Assigned, id); enabled != slices.Contains(current, id) {
				changes[id] = enabled
			}
		}
	} else {
		changes[permission] = *body.Enabled
	}
	// Lock the actor's delegation authority until commit. Independent financial
	// roles cannot be delegated by an access administrator who lacks them.
	for _, role := range []struct{ key, table string }{{"access", "access_admins"}, {"payment_review", "payment_review_admins"}, {"discount_admin", "discount_admins"}} {
		needed := role.key == "access"
		for key := range changes {
			if financialRole(key) == role.key {
				needed = true
			}
		}
		if !needed {
			continue
		}
		var owner uuid.UUID
		if err = tx.QueryRow(r.Context(), "SELECT user_id FROM "+role.table+" WHERE user_id=$1 FOR SHARE", actor).Scan(&owner); err != nil {
			writeJSONError(w, 403, "outside delegation scope")
			return
		}
	}
	for permission, enabled := range changes {
		table := map[string]string{"payment_review": "payment_review_admins", "discount_admin": "discount_admins"}[permission]
		if table == "" {
			if enabled {
				_, err = tx.Exec(r.Context(), "INSERT INTO admin_section_permissions(user_id,permission) VALUES($1,$2) ON CONFLICT DO NOTHING", target, permission)
			} else {
				_, err = tx.Exec(r.Context(), "DELETE FROM admin_section_permissions WHERE user_id=$1 AND permission=$2", target, permission)
			}
		} else if enabled {
			_, err = tx.Exec(r.Context(), "INSERT INTO "+table+"(user_id) VALUES($1) ON CONFLICT DO NOTHING", target)
		} else {
			_, err = tx.Exec(r.Context(), "DELETE FROM "+table+" WHERE user_id=$1", target)
		}
		if err != nil {
			writeJSONError(w, 500, "database error")
			return
		}
		_, err = tx.Exec(r.Context(), "INSERT INTO admin_permission_events(actor_id,target_id,permission,enabled) VALUES($1,$2,$3,$4)", actor, target, permission, enabled)
		if err != nil {
			writeJSONError(w, 500, "audit write failed")
			return
		}
	}
	if err = tx.Commit(r.Context()); err != nil {
		writeJSONError(w, 500, "database error")
		return
	}
	if batch {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	writeJSON(w, 200, map[string]any{"userId": target, "permission": permission, "enabled": *body.Enabled})
}
