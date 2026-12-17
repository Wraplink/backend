package payments

import (
	"slices"
	"strings"
)

// Only union sources the caller may see. Each branch contributes at most eight
// records and no customer identity, message contents or payment details.
func activitySQL(perms []string) string {
	sources := []operation{
		{PermissionUsers, "SELECT 'registration' kind,created_at stamp,id::text ref FROM users"},
		{PermissionOrders, "SELECT 'order' kind,created_at stamp,order_number::text ref FROM user_subscriptions"},
		{PermissionOrders, "SELECT 'activation' kind,activated_at stamp,order_number::text ref FROM user_subscriptions WHERE activated_at IS NOT NULL"},
		{PermissionOrders, "SELECT status kind,coalesce(completed_at,updated_at) stamp,subscription_id::text ref FROM payments WHERE status IN ('failed','succeeded') AND subscription_id IS NOT NULL"},
		{PermissionSupport, "SELECT 'ticket' kind,created_at stamp,id::text ref FROM support_tickets"},
		{PermissionContactMessages, "SELECT 'contact' kind,created_at stamp,id::text ref FROM contact_messages"},
		{"access", "SELECT 'permission' kind,created_at stamp,id::text ref FROM admin_permission_events"},
		{"payment_review", "SELECT decision kind,created_at stamp,id::text ref FROM payment_review_events"},
	}
	var parts []string
	for _, s := range sources {
		if slices.Contains(perms, s.permission) {
			parts = append(parts, "("+s.query+" ORDER BY stamp DESC LIMIT 8)")
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return "SELECT coalesce(jsonb_agg(e ORDER BY stamp DESC),'[]') FROM (SELECT * FROM (" + strings.Join(parts, " UNION ALL ") + ") allowed ORDER BY stamp DESC LIMIT 16) e"
}
