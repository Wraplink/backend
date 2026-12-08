// Package emailnotifications defines the stable user email event catalog.
package emailnotifications

// Event describes a supported email notification. Required events are
// authentication flows and must not be disabled by optional-email settings.
type Event struct {
 Code string
 Category string
 DefaultEnabled bool
 Required bool
}

var catalog = []Event{
	{"BANDWIDTH_50_PERCENT", "bandwidth", false, false},
	{"BANDWIDTH_70_PERCENT", "bandwidth", false, false},
	{"BANDWIDTH_80_PERCENT", "bandwidth", true, false},
	{"BANDWIDTH_90_PERCENT", "bandwidth", true, false},
	{"BANDWIDTH_95_PERCENT", "bandwidth", false, false},
	{"BANDWIDTH_100_PERCENT", "bandwidth", true, false},
	{"BANDWIDTH_RESET", "bandwidth", false, false},
	{"BANDWIDTH_ADDED", "bandwidth", true, false},
	{"BANDWIDTH_LOW_REMAINING", "bandwidth", false, false},
	{"BANDWIDTH_UNUSUAL_USAGE", "bandwidth", false, false},
	{"PLAN_ACTIVATED", "subscription", true, false},
	{"PLAN_EXPIRES_7_DAYS", "subscription", true, false},
	{"PLAN_EXPIRES_3_DAYS", "subscription", true, false},
	{"PLAN_EXPIRES_24_HOURS", "subscription", true, false},
	{"PLAN_EXPIRES_1_HOUR", "subscription", false, false},
	{"PLAN_EXPIRED", "subscription", true, false},
	{"PLAN_RENEWED", "subscription", true, false},
	{"PLAN_CHANGED", "subscription", true, false},
	{"PLAN_CANCELLED", "subscription", true, false},
	{"PLAN_SUSPENDED", "subscription", true, false},
	{"PLAN_REACTIVATED", "subscription", true, false},
	{"STARTER_PLAN_ACTIVATED", "subscription", true, false},
	{"STARTER_PLAN_EXPIRED", "subscription", true, false},
	{"FREE_PLAN_ACTIVATED", "subscription", true, false},
	{"ORDER_CREATED", "payment", true, false},
	{"ORDER_PAID", "payment", true, false},
	{"ORDER_PAYMENT_FAILED", "payment", true, false},
	{"ORDER_CANCELLED", "payment", true, false},
	{"PAYMENT_PENDING_REVIEW", "payment", true, false},
	{"PAYMENT_APPROVED", "payment", true, false},
	{"PAYMENT_REJECTED", "payment", true, false},
	{"PAYMENT_REFUNDED", "payment", true, false},
	{"WALLET_CREDITED", "payment", true, false},
	{"WALLET_DEBITED", "payment", false, false},
	{"WALLET_LOW_BALANCE", "payment", false, false},
	{"ACCOUNT_REGISTERED", "security", true, false},
	{"EMAIL_VERIFICATION_REQUESTED", "security", true, true},
	{"EMAIL_VERIFIED", "security", false, false},
	{"PASSWORD_RESET_REQUESTED", "security", true, true},
	{"PASSWORD_CHANGED", "security", true, false},
	{"EMAIL_CHANGED", "security", true, false},
	{"NEW_DEVICE_LOGIN", "security", true, false},
	{"SUSPICIOUS_LOGIN", "security", true, false},
	{"ACCOUNT_LOCKED", "security", true, false},
	{"ACCOUNT_UNLOCKED", "security", true, false},
	{"ACCOUNT_DISABLED", "security", true, false},
	{"ACCOUNT_DELETION_REQUESTED", "security", true, false},
	{"NETWORK_SERVICE_INTERRUPTED", "network", true, false},
	{"NETWORK_SERVICE_RESTORED", "network", true, false},
	{"NETWORK_MAINTENANCE_SCHEDULED", "network", true, false},
	{"NETWORK_MAINTENANCE_COMPLETED", "network", false, false},
	{"NETWORK_ROUTE_CHANGED", "network", false, false},
	{"NETWORK_IP_CHANGED", "network", true, false},
	{"NETWORK_SESSION_DISCONNECTED", "network", false, false},
	{"NETWORK_CONFIGURATION_ACTION_REQUIRED", "network", true, false},
	{"DISCOUNT_ASSIGNED", "promotion", true, false},
	{"DISCOUNT_EXPIRES_SOON", "promotion", false, false},
	{"DISCOUNT_EXPIRED", "promotion", false, false},
	{"PROMOTION_AVAILABLE", "promotion", false, false},
	{"SPECIAL_OFFER", "promotion", false, false},
	{"USER_INACTIVE", "promotion", false, false},
	{"USER_NO_PLAN_PURCHASED", "promotion", false, false},
	{"SUPPORT_TICKET_CREATED", "support", true, false},
	{"SUPPORT_TICKET_REPLIED", "support", true, false},
	{"SUPPORT_TICKET_RESOLVED", "support", true, false},
	{"SUPPORT_TICKET_CLOSED", "support", false, false},
	{"ADMIN_MESSAGE_RECEIVED", "support", true, false},
	{"REFERRAL_REGISTERED", "rewards", false, false},
	{"REFERRAL_REWARD_GRANTED", "rewards", true, false},
	{"LOYALTY_REWARD_GRANTED", "rewards", true, false},
	{"TERMS_UPDATED", "announcement", true, false},
	{"PRIVACY_POLICY_UPDATED", "announcement", true, false},
	{"SERVICE_FEATURE_AVAILABLE", "announcement", false, false},
	{"SERVICE_ANNOUNCEMENT", "announcement", true, false},
}

// Catalog returns a copy so callers cannot mutate the registry.
func Catalog() []Event {
 return append([]Event(nil), catalog...)
}

// Lookup resolves an event by its stable code.
func Lookup(code string) (Event, bool) {
 for _, event := range catalog {
  if event.Code == code { return event, true }
 }
 return Event{}, false
}
