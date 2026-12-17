package httpserver

import (
	"backend/internal/auth"
	"backend/internal/contentprotection"
	"backend/internal/dashboard"
	"backend/internal/dnsdomains"
	"backend/internal/dnsregistry"
	"backend/internal/emailnotifications"
	"backend/internal/mailcenter"
	"backend/internal/networkaccess"
	"backend/internal/networkentitlement"
	"backend/internal/networksessions"
	"backend/internal/notifications"
	"backend/internal/payments"
	"backend/internal/plans"
	"backend/internal/proxycredentials"
	"backend/internal/routeinventory"
	"backend/internal/security"
	"backend/internal/slackreport"
	"backend/internal/subscriptions"
	"backend/internal/support"
	"backend/internal/user"
	"log/slog"
	"net/http"
	"os"
	"time"

	"github.com/go-chi/chi/v5"
)

func NewRouter(
	plansHandler *plans.Handler,
	supportHandler *support.Handler,
	alertHandler *slackreport.AlertHandler,
	notificationsHandler *notifications.Handler,
	subscriptionsHandler *subscriptions.Handler,
	paymentsHandler *payments.Handler,
	depositHandler *payments.DepositHandler,
	networkHandler *networkaccess.Handler,
	dashboardHandler *dashboard.Handler,
	entitlementHandler *networkentitlement.Handler,
	dnsRegistryHandler *dnsregistry.Handler,
	content *contentprotection.Service,
	routeInventoryHandler routeinventory.Handler,
	dnsDomainsHandler *dnsdomains.Handler,
	registerHandler *auth.RegisterHandler,
	loginHandler *auth.LoginHandler,
	googleHandler *auth.GoogleAuthHandler,
	refreshHandler *auth.RefreshHandler,
	logoutHandler *auth.LogoutHandler,
	emailVerificationHandler *auth.EmailVerificationHandler,
	resendVerificationHandler *auth.ResendVerificationHandler,
	passwordResetHandler *auth.PasswordResetHandler,
	meHandler *user.MeHandler,
	passwordChangeHandler *auth.PasswordChangeHandler,
	accountDeleteHandler *auth.AccountDeleteHandler,
	sessionManagementHandler *auth.SessionManagementHandler,
	revokeOthersHandler *auth.RevokeOthersHandler,
	registrationRateLimitMiddleware func(http.Handler) http.Handler,
	captchaMiddleware func(http.Handler) http.Handler,
	resendVerificationRateLimitMiddleware func(http.Handler) http.Handler,
	requireAuthMiddleware func(http.Handler) http.Handler,
	passwordResetRateLimitMiddleware func(http.Handler) http.Handler,
	cors *security.CORS,
	logger *slog.Logger,
	extras ...any,
) http.Handler {
	var proxyHandler *proxycredentials.Handler
	var center *mailcenter.Handler
	var emailAdmin *emailnotifications.AdminHandler
	var onlineHandler *networksessions.AdminHandler
	var agentHandler *networksessions.AgentHandler
	for _, extra := range extras {
		switch h := extra.(type) {
		case *mailcenter.Handler:
			center = h
		case *proxycredentials.Handler:
			proxyHandler = h
		case *emailnotifications.AdminHandler:
			emailAdmin = h
		case *networksessions.AdminHandler:
			onlineHandler = h
		case *networksessions.AgentHandler:
			agentHandler = h
		}
	}
	r := chi.NewRouter()

	r.Use(security.RequestID)
	r.Use(security.Recovery(logger))
	r.Use(security.RequestLogger(logger))
	r.Use(cors.Middleware)
	r.Use(security.SecurityHeaders)
	if proxyHandler != nil {
		limiter := security.NewRateLimiter(600, time.Minute)
		userLimiter := security.NewRateLimiter(10, time.Minute)
		r.With(limiter.Middleware(func(*http.Request) string { return "proxy-auth" })).Post("/api/v1/internal/network/proxy/authenticate", proxyHandler.Authenticate)
		r.With(requireAuthMiddleware, userLimiter.Middleware(func(*http.Request) string { return "proxy-credentials" })).Post("/api/v1/me/proxy/credentials", proxyHandler.Rotate)
		r.With(requireAuthMiddleware, userLimiter.Middleware(func(*http.Request) string { return "proxy-credentials" })).Put("/api/v1/me/proxy/credentials", proxyHandler.SaveCustom)
		r.With(requireAuthMiddleware).Delete("/api/v1/me/proxy/credentials", proxyHandler.Revoke)
		r.With(requireAuthMiddleware).Get("/api/v1/me/proxy/nodes", proxyHandler.Nodes)
		r.Post("/api/v1/internal/network/proxy/renew", proxyHandler.Renew)
		r.Post("/api/v1/internal/network/proxy/usage/reserve", proxyHandler.ReserveUsage)
		r.Post("/api/v1/internal/network/proxy/usage/activate", proxyHandler.ActivateUsage)
		r.Post("/api/v1/internal/network/proxy/usage/settle", proxyHandler.SettleUsage)
		r.Post("/api/v1/internal/network/proxy/usage/reconciled", proxyHandler.ReconciledUsage)
		r.Post("/api/v1/internal/network/proxy/nodes/register", proxyHandler.RegisterNode)
		r.Post("/api/v1/internal/network/proxy/sessions/report", proxyHandler.ReportSession)
		r.Post("/api/v1/internal/network/proxy/sessions/commands", proxyHandler.Commands)
		r.Post("/api/v1/internal/network/proxy/sessions/ack", proxyHandler.Acknowledge)
	}
	ledger := registerEdgeAccounting(r, proxyHandler, agentHandler)

	if alertHandler.Enabled() {
		r.Post("/api/v1/internal/alerts", alertHandler.Ingest)
	}
	r.Get("/health/live", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})

	r.With(registrationRateLimitMiddleware, captchaMiddleware).Post("/api/v1/contact", supportHandler.PublicContact)
	r.Get("/api/v1/payment-cards", paymentsHandler.ListPaymentCards)
	r.Get("/api/v1/payment-methods", paymentsHandler.ListPaymentMethods)
	r.Get("/api/v1/plans", plansHandler.List)
	if center != nil {
		r.Route("/api/v1/admin/mail", func(r chi.Router) {
			r.Use(requireAuthMiddleware, paymentsHandler.SectionMiddleware("mail_center"))
			center.Routes(r, paymentsHandler.SectionMiddleware("mail_manage"), paymentsHandler.SectionMiddleware("mail_delete"))
		})
	}
	r.Get("/api/v1/plans/{code}", plansHandler.Get)
	if emailAdmin != nil {
		r.Route("/api/v1/admin/email-notifications", func(r chi.Router) {
			r.Use(requireAuthMiddleware, paymentsHandler.SectionMiddleware(payments.PermissionEmailNotifications))
			emailAdmin.Routes(r)
		})
	}
	if emailAdmin != nil {
		r.Route("/api/v1/me/email-notifications", func(r chi.Router) {
			r.Use(requireAuthMiddleware)
			r.Get("/preferences", emailAdmin.Preferences)
			r.Patch("/preferences/{code}", emailAdmin.SetPreference)
		})
	}
	r.Route("/api/v1/admin/plans", func(r chi.Router) {
		r.Use(requireAuthMiddleware)
		r.Use(paymentsHandler.SectionMiddleware(payments.PermissionPlans))
		r.Get("/", plansHandler.AdminList)
		r.Put("/", plansHandler.AdminSave)
		r.Delete("/{code}", plansHandler.AdminRetire)
	})

	if depositHandler.DevelopmentSettlementEnabled() {
		r.Post("/api/v1/dev/deposits/{depositID}/settle", depositHandler.SettleDevelopment)
	}

	if networkHandler.UsageIngestEnabled() {
		r.Post("/api/v1/internal/usage/reports", networkHandler.IngestUsage)
		r.Post("/api/v1/internal/network/usage", networkHandler.IngestEdgeUsage)
	}

	if entitlementHandler.SnapshotEnabled() {
		r.Get(
			"/api/v1/internal/network/entitlements",
			entitlementHandler.Snapshot,
		)
	}

	// Session endpoints are opt-in until agent-specific credentials have been
	// provisioned. Every handler independently authenticates the agent token.
	if agentHandler != nil && os.Getenv("WRAPLINK_NETWORK_SESSIONS_ENABLED") == "true" {
		r.Post("/api/v1/internal/network/sessions/report", agentHandler.Report)
		r.Get("/api/v1/internal/network/sessions/commands", agentHandler.Commands)
		r.Post("/api/v1/internal/network/sessions/commands/{commandID}/ack", agentHandler.Acknowledge)
	}
	if dnsRegistryHandler.Enabled() {
		r.Post(
			"/api/v1/internal/network/dns-controls/register",
			dnsRegistryHandler.Register,
		)
		r.Get(
			"/api/v1/internal/network/dns-controls",
			dnsRegistryHandler.List,
		)
		r.Get("/api/v1/internal/network/domains", dnsRegistryHandler.SnapshotPolicies)
		r.Get("/api/v1/internal/network/content-protection", content.Node)
		r.Post("/api/v1/internal/network/content-protection/ack", content.Ack)
		r.Post("/api/v1/internal/network/agents/register", dnsRegistryHandler.RegisterAgent)
		r.Post("/api/v1/internal/network/agents/heartbeat", dnsRegistryHandler.HeartbeatAgent)
		r.Get("/api/v1/internal/network/agents/snapshot", dnsRegistryHandler.AgentSnapshot)
		if dnsRegistryHandler.SharedAllocationsEnabled() {
			r.Get("/api/v1/internal/network/allocations/snapshot", dnsRegistryHandler.SharedAllocationSnapshot)
			r.Post("/api/v1/internal/network/allocations/poll", dnsRegistryHandler.SharedAllocationPoll)
			r.Post("/api/v1/internal/network/allocations/report", dnsRegistryHandler.SharedAllocationReport)
			r.Post("/api/v1/internal/network/allocations/heartbeat", dnsRegistryHandler.SharedAllocationHeartbeat)
		}
		r.Post("/api/v1/internal/network/route-agent-ips", routeInventoryHandler.RegisterInventory)
		r.Post("/api/v1/internal/network/route-assignments/report", routeInventoryHandler.ReportAssignment)
		r.Post("/api/v1/internal/network/agents/forwarding-health", routeInventoryHandler.ReportForwardingHealth)
		r.Get("/api/v1/internal/network/managed-domains", dnsDomainsHandler.Snapshot)
		r.Post("/api/v1/internal/network/dns-queries/batch", dnsRegistryHandler.IngestDNSQueries)
		r.Post("/api/v1/internal/network/dns-activity", dnsRegistryHandler.DNSActivity)
	}

	r.Route("/api/v1/admin/dns/domains", func(r chi.Router) {
		r.Use(requireAuthMiddleware)
		r.Use(paymentsHandler.SectionMiddleware(payments.PermissionDomainPolicies))
		dnsDomainsHandler.Routes(r)
	})
	r.Route("/api/v1/admin/network", func(r chi.Router) {
		r.Use(requireAuthMiddleware)
		monitor := r.With(paymentsHandler.SectionMiddleware(payments.PermissionNetworkMonitor))
		manage := r.With(paymentsHandler.SectionMiddleware(payments.PermissionNetworkManage))
		if proxyHandler != nil {
			monitor.Get("/proxy/nodes", proxyHandler.AdminNodes)
			monitor.Get("/proxy/authorizations", proxyHandler.AdminIPAuthorizations)
			manage.Put("/proxy/nodes/{nodeID}", proxyHandler.AdminUpdateNode)
			manage.Delete("/proxy/authorizations/{authorizationID}", proxyHandler.AdminRevokeIP)
		}
		if ledger != nil {
			monitor.Get("/usage/holds", ledger.Holds)
			manage.Post("/usage/reconcile", ledger.ReconcileUsage)
		}

		monitor.Get("/ip-reservations", entitlementHandler.AdminFindIPReservation)
		manage.Get("/connection-lifecycle", dnsRegistryHandler.ConnectionLifecycle)
		manage.Put("/connection-lifecycle", dnsRegistryHandler.ConnectionLifecycle)
		manage.Delete("/ip-reservations/{reservationID}", entitlementHandler.AdminReleaseIPReservation)
		monitor.Get("/dns-controls", dnsRegistryHandler.AdminNodes)
		monitor.Get("/dns-queries", dnsRegistryHandler.AdminDNSQueries)
		manage.Delete("/dns-queries", dnsRegistryHandler.AdminClearDNSQueries)
		monitor.Get("/agents", dnsRegistryHandler.AdminAgents)
		if onlineHandler != nil {
			online := onlineHandler
			monitor.Get("/sessions", online.ListSessions)
			manage.Post("/sessions/{sessionID}/disconnect", online.Disconnect)
			manage.Get("/disconnect-commands/{commandID}", online.CommandStatus)
		}
		manage.Delete("/nodes/{type}/{id}", dnsRegistryHandler.AdminRemoveNode)
		r.With(paymentsHandler.SectionMiddleware(payments.PermissionNetworkMonitor, payments.PermissionDomainPolicies)).Get("/route-agent-ips", routeInventoryHandler.AdminInventory)
		r.Group(func(r chi.Router) {
			r.Use(paymentsHandler.SectionMiddleware(payments.PermissionDomainPolicies))
			r.Get("/domains", dnsRegistryHandler.AdminPolicies)
			r.Get("/content-protection", content.Status)
			r.Put("/content-protection/settings", content.Change("settings"))
			r.Put("/content-protection/source", content.Change("source"))
			r.Post("/content-protection/sync", content.Change("sync"))
			r.Post("/content-protection/rollback", content.Change("rollback"))
			r.Get("/proxy-blocked-networks", dnsRegistryHandler.AdminProxyBlockedNetworks)
			r.Put("/proxy-blocked-networks", dnsRegistryHandler.AdminProxyBlockedNetworks)
			r.Put("/domains", dnsRegistryHandler.PutPolicy)
			r.Delete("/domains/{domain}", dnsRegistryHandler.DeletePolicy)
		})
	})

	r.Route("/api/v1/admin/starter-policies", func(r chi.Router) {
		r.Use(requireAuthMiddleware)
		r.Use(paymentsHandler.SectionMiddleware(payments.PermissionStarterPlans))
		admin := subscriptionsHandler.AdminStarterPolicies()
		r.Get("/", admin.List)
		r.Post("/", admin.Create)
		r.Patch("/{policyID}", admin.SetEnabled)
	})

	r.Route("/api/v1/admin/access", func(r chi.Router) {
		r.Use(requireAuthMiddleware)
		r.Get("/me", paymentsHandler.AdminCapabilities)
  r.Get("/operations", paymentsHandler.Operations(func() time.Duration {return dnsRegistryHandler.HealthTTL()}))
  r.Put("/operations/reads", paymentsHandler.ReadOperations)
		r.Get("/permissions", paymentsHandler.ListAdminPermissions)
		r.Get("/users", paymentsHandler.AdminUsers)
		r.Patch("/users/{userID}/status", paymentsHandler.AdminUpdateUserStatus)
		r.Get("/orders", paymentsHandler.AdminOrders)
		r.Put("/users/{userID}/permissions/{permission}", paymentsHandler.UpdateAdminPermission)
	})

	contacts := r.With(requireAuthMiddleware, paymentsHandler.SectionMiddleware(payments.PermissionContactMessages))
	contacts.Get("/api/v1/admin/contact-messages", supportHandler.AdminContactMessages)
	contacts.Patch("/api/v1/admin/contact-messages/{id}/status", supportHandler.ContactStatus)
	r.Route("/api/v1/admin/payment-reviews", func(r chi.Router) {
		r.Use(requireAuthMiddleware)
		r.Get("/discounts", paymentsHandler.AdminListDiscounts)
		r.Get("/discounts/customers", paymentsHandler.AdminDiscountCustomers)
		r.Post("/discounts", paymentsHandler.AdminCreateDiscount)
		r.Post("/discounts/{discountID}/disable", paymentsHandler.AdminDisableDiscount)
		r.Post("/discounts/{discountID}/send-email", paymentsHandler.AdminSendDiscountEmail)
		r.Get("/cards", paymentsHandler.AdminListPaymentCards)
		r.Put("/methods/{method}", paymentsHandler.AdminSetPaymentMethod)
		r.Post("/cards", paymentsHandler.AdminCreatePaymentCard)
		r.Patch("/cards/{cardID}", paymentsHandler.AdminSetPaymentCardActive)
		r.Get("/receipts", paymentsHandler.PendingReceipts)
		r.Get("/wallet-receipts", depositHandler.PendingCardReceipts)
		r.Get("/wallet-receipts/{receiptID}/attachment", depositHandler.CardReceiptAttachment)
		r.Post("/wallet-receipts/{receiptID}/decision", depositHandler.DecideCardReceipt)
		r.Get("/receipts/{receiptID}/attachment", paymentsHandler.ReceiptAttachment)
		r.Post("/receipts/{receiptID}/decision", paymentsHandler.ReviewReceipt)
	})

	r.Route("/api/v1/admin/support", func(r chi.Router) {
		r.Use(requireAuthMiddleware, paymentsHandler.SectionMiddleware(payments.PermissionSupport))
		r.Get("/tickets", supportHandler.AdminList)
		r.Get("/tickets/{ticketID}", supportHandler.AdminDetail)
		r.Post("/tickets/{ticketID}/messages", supportHandler.AdminMessage)
		r.Patch("/tickets/{ticketID}/status", supportHandler.AdminStatus)
	})
	r.Route("/api/v1/notifications", func(r chi.Router) {
		r.Use(requireAuthMiddleware)
		r.Get("/", notificationsHandler.List)
		r.Post("/read-all", notificationsHandler.ReadAll)
		r.Post("/{notificationID}/read", notificationsHandler.Read)
		r.Get("/preferences", notificationsHandler.Preferences)
		r.Put("/preferences", notificationsHandler.SavePreferences)
	})
	r.Route("/api/v1/support", func(r chi.Router) {
		r.Use(requireAuthMiddleware)
		r.Get("/tickets", supportHandler.MyList)
		r.Post("/tickets", supportHandler.Create)
		r.Get("/tickets/{ticketID}", supportHandler.MyDetail)
		r.Post("/tickets/{ticketID}/messages", supportHandler.MyMessage)
		r.Patch("/tickets/{ticketID}/status", supportHandler.MyStatus)
	})
	r.Route("/api/v1/admin/auth/google", func(r chi.Router) {
		r.Use(requireAuthMiddleware, paymentsHandler.SectionMiddleware(payments.PermissionAuthentication))
		r.Get("/settings", googleHandler.AdminSettings)
		r.Put("/settings", googleHandler.UpdateSettings)
	})
	r.Route("/api/v1/auth", func(r chi.Router) {
		r.With(registrationRateLimitMiddleware, captchaMiddleware).Post("/register", registerHandler.Register)
		r.Post("/login", loginHandler.Login)
		r.Get("/google", googleHandler.Availability)
		r.Post("/google/login", googleHandler.StartLogin)
		r.With(registrationRateLimitMiddleware, captchaMiddleware).Post("/google/register", googleHandler.StartRegistration)
		r.Get("/google/callback", googleHandler.Callback)
		r.Post("/verify-email", emailVerificationHandler.Verify)
		r.With(resendVerificationRateLimitMiddleware, captchaMiddleware).Post("/resend-verification", resendVerificationHandler.Resend)
		r.Post("/refresh", refreshHandler.Refresh)
		r.With(requireAuthMiddleware).Post("/logout", logoutHandler.Logout)
		r.With(passwordResetRateLimitMiddleware, captchaMiddleware).Post("/password-reset/request", passwordResetHandler.Request)
		r.Post("/password-reset/confirm", passwordResetHandler.Confirm)
	})

	r.Route("/api/v1/me", func(r chi.Router) {
		r.Use(requireAuthMiddleware)

		r.Get("/", meHandler.Get)
		r.Patch("/", meHandler.Update)
		r.Delete("/", accountDeleteHandler.Delete)
		r.Get("/appearance", meHandler.GetAppearance)
		r.Put("/appearance", meHandler.SetAppearance)
		r.Post("/password", passwordChangeHandler.Change)

		r.Get("/sessions", sessionManagementHandler.List)
		r.Delete("/sessions/{sessionID}", sessionManagementHandler.Revoke)
		r.Post("/sessions/revoke-others", revokeOthersHandler.Revoke)

		r.Post("/subscriptions", subscriptionsHandler.CreatePending)
		r.Get("/free-plans/claims", subscriptionsHandler.MyFreeClaims)
		r.Post("/free-plans/claim", subscriptionsHandler.ClaimMarketFree)
		r.Get("/starter-claims", subscriptionsHandler.MyStarterClaims)
		r.Post("/starter-claims/{claimID}/activate", subscriptionsHandler.ActivateStarter)
		r.Get("/subscriptions", subscriptionsHandler.List)
		r.Get("/subscriptions/current", subscriptionsHandler.Current)
		r.Delete("/subscriptions/{subscriptionID}", subscriptionsHandler.CancelPending)
		r.Post("/subscriptions/{subscriptionID}/pay-with-wallet", paymentsHandler.PaySubscriptionWithWallet)
		r.Post("/checkout/discount-quote", paymentsHandler.BasketDiscountQuote)
		r.Post("/subscriptions/{subscriptionID}/discount-quote", paymentsHandler.DiscountQuote)
		r.Post("/checkout/card-receipt", paymentsHandler.SubmitGroupedCardReceipt)
		r.Post("/subscriptions/{subscriptionID}/card-receipt", paymentsHandler.SubmitCardReceipt)
		r.Get("/subscriptions/{subscriptionID}/card-receipt", paymentsHandler.CardReceipt)

		r.Get("/dashboard", dashboardHandler.Summary)
		if onlineHandler != nil && onlineHandler.Repository != nil {
			r.Get("/network/session-status", onlineHandler.Repository.UserStatusHandler)
			r.Get("/network/session-stream", onlineHandler.Repository.UserStatusStream)
			r.Get("/network/session-history", onlineHandler.Repository.UserHistoryHandler)
			r.Get("/network/sessions", onlineHandler.Repository.UserSessionsHandler)
			r.Post("/network/sessions/{sessionID}/disconnect", onlineHandler.Repository.UserDisconnectHandler)
			r.Get("/network/disconnect-commands/{commandID}", onlineHandler.Repository.UserCommandHandler)
		}
		r.Get("/network/access", networkHandler.Access)
		r.Post("/network/diagnostics/{type}", networkHandler.Diagnostic)
		r.Get("/network/events", entitlementHandler.Events)
		r.Get("/network/mode", entitlementHandler.GetMode)
		r.Put("/network/mode", entitlementHandler.SetMode)
		r.Post("/network/entitlement", entitlementHandler.Activate)
		r.Get("/network/entitlement", entitlementHandler.Current)
		r.Delete("/network/entitlement", entitlementHandler.Deactivate)
		r.Post("/network/ip-approvals", entitlementHandler.CreateIPApproval)
		r.Post("/network/ip-approvals/confirm", entitlementHandler.ConfirmIPApproval)
		r.Get("/network/saved-ips", entitlementHandler.GetSavedIPs)
		r.Patch("/network/saved-ips", entitlementHandler.UpdateSavedIP)
		r.Delete("/network/saved-ips", entitlementHandler.DeleteSavedIP)
		r.Get("/usage", networkHandler.Usage)

		r.Get("/wallet", paymentsHandler.Wallet)
		r.Get("/wallet/transactions", paymentsHandler.Transactions)

		r.Post("/deposits", depositHandler.Create)
		r.Post("/deposits/card-receipt", depositHandler.SubmitCardReceipt)
		r.Get("/deposits", depositHandler.List)
		r.Get("/deposits/{depositID}", depositHandler.Get)

		r.Get("/payments", paymentsHandler.Payments)
		r.Get("/payments/{paymentID}", paymentsHandler.Payment)
	})

	return r
}

// Edge agents authenticate with session credentials independently of Proxy.
// Keep existing Proxy deployments working during a rolling upgrade.
func registerEdgeAccounting(r chi.Router, ledger *proxycredentials.Handler, agent *networksessions.AgentHandler) *proxycredentials.Handler {
	if ledger == nil {
		if agent == nil || agent.Repository == nil {
			return nil
		}
		ledger = &proxycredentials.Handler{Store: proxycredentials.Store{DB: agent.Repository.DB}}
	}
	edgeAllowance := proxycredentials.EdgeAllowanceHandler{Store: ledger.Store}
	r.Post("/api/v1/internal/network/sni-bandwidth/reserve", edgeAllowance.Routes("reserve"))
	r.Post("/api/v1/internal/network/sni-bandwidth/activate", edgeAllowance.Routes("activate"))
	r.Post("/api/v1/internal/network/sni-bandwidth/settle", edgeAllowance.Routes("settle"))
	r.Post("/api/v1/internal/network/sni-bandwidth/reconciled", edgeAllowance.Routes("reconciled"))
	r.Post("/api/v1/internal/network/route-bandwidth/reserve", edgeAllowance.RouteBandwidth("reserve"))
	r.Post("/api/v1/internal/network/route-bandwidth/activate", edgeAllowance.RouteBandwidth("activate"))
	r.Post("/api/v1/internal/network/route-bandwidth/settle", edgeAllowance.RouteBandwidth("settle"))
	r.Post("/api/v1/internal/network/route-bandwidth/reconciled", edgeAllowance.RouteBandwidth("reconciled"))
	return ledger
}
