package payments

import "slices"

// Existing bundles retain their historical operations. No assignment is backfilled.
var implies = map[string][]string{
	"payment_review":    {"receipts_view", "receipts_decide", "wallet_decide"},
	"discount_admin":    {"discounts_view", "discounts_create", "discounts_disable", "discounts_email"},
	"receipts_decide":   {"receipts_view"},
	"wallet_decide":     {"receipts_view"},
	"discounts_create":  {"discounts_view"},
	"discounts_disable": {"discounts_view"},
	"discounts_email":   {"discounts_view"},

	"plans":               {"plans_view", "plans_save", "plans_retire"},
	"starter_plans":       {"starter_view", "starter_create", "starter_update"},
	"support":             {"tickets_view", "tickets_reply", "tickets_status"},
	"contact_messages":    {"contacts_view", "contacts_update"},
	"authentication":      {"auth_view", "auth_update"},
	"network_manage":      {"network_monitor", "sessions_disconnect", "dns_clear", "nodes_delete", "ip_release", "lifecycle_manage", "usage_reconcile", "proxy_update", "proxy_revoke"},
	"network_monitor":     {"sessions_view", "dns_view", "proxy_view"},
	"domain_policies":     {"domains_view", "domains_save", "domains_delete", "protection_view", "protection_manage", "blocked_manage"},
	"domains_save":        {"domains_view"},
	"domains_delete":      {"domains_view"},
	"payment_methods":     {"methods_view", "methods_update", "cards_create", "cards_update"},
	"email_notifications": {"email_view", "email_settings", "email_test", "email_publish", "email_message"},
	"plans_save":          {"plans_view"},
	"plans_retire":        {"plans_view"},
	"starter_create":      {"starter_view"},
	"starter_update":      {"starter_view"},
	"tickets_reply":       {"tickets_view"},
	"tickets_status":      {"tickets_view"},
	"contacts_update":     {"contacts_view"},
	"auth_update":         {"auth_view"},
	"sessions_disconnect": {"sessions_view"},
	"dns_clear":           {"dns_view"},
	"nodes_delete":        {"network_monitor"},
	"ip_release":          {"network_monitor"},
	"lifecycle_manage":    {"network_monitor"},
	"usage_reconcile":     {"network_monitor"},
	"proxy_update":        {"proxy_view"},
	"proxy_revoke":        {"proxy_view"},
	"protection_manage":   {"protection_view"},
	"currencies_manage":   {"currencies_view"},
	"rates_manage":        {"currencies_view"},
	"methods_update":      {"methods_view"},
	"cards_create":        {"methods_view"},
	"cards_update":        {"methods_view"},
	"email_settings":      {"email_view"},
	"email_test":          {"email_view"},
	"email_publish":       {"email_view"},
	"email_message":       {"email_view"},
}

func expandSections(direct []string) []string {
	result := slices.Clone(direct)
	for i := 0; i < len(result); i++ {
		for _, child := range implies[result[i]] {
			if !slices.Contains(result, child) {
				result = append(result, child)
			}
		}
	}
	return result
}

// Resolve alternatives before the database check. Never accept an implied parent.
func grantSources(required []string) []string {
	result := slices.Clone(required)
	for _, grant := range sectionPermissions {
		if slices.Contains(result, grant) {
			continue
		}
		for _, action := range expandSections([]string{grant}) {
			if slices.Contains(required, action) {
				result = append(result, grant)
				break
			}
		}
	}
	return result
}

// Financial delegations are independent of general access administration.
func financialRole(key string) string {
	// Payment reviewers with access administration may delegate these grants.
	// Review authority alone does not grant financial configuration access.
	switch key {
	case "currencies_view", "currencies_manage", "rates_manage", "tax_manage", "fees_manage", "financial_reports_view":
		return "payment_review"
	}
	for _, parent := range []string{"payment_review", "discount_admin"} {
		if key == parent || slices.Contains(implies[parent], key) {
			return parent
		}
	}
	return ""
}
