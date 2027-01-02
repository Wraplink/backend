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
	"backend/internal/requestcontext"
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
		r.With(limiter.Middleware(func(*http.Request) string { return "proxy-auth" })).Post("/api/v1/internal/network/proxy/authenticate", proxyHandler.Authenticate)
		r.With(requireAuthMiddleware).Get("/api/v1/me/proxy/nodes", proxyHandler.Nodes)
		r.Post("/api/v1/internal/network/proxy/renew", proxyHandler.Renew)
		r.Post("/api/v1/internal/network/proxy/usage/reserve", proxyHandler.ReserveUsage)
		r.Post("/api/v1/internal/network/proxy/usage/activate", proxyHandler.ActivateUsage)
		r.Post("/api/v1/internal/network/proxy/usage/settle", proxyHandler.SettleUsage)
		r.Post("/api/v1/internal/network/proxy/usage/reconciled", proxyHandler.ReconciledUsage)
		r.Post("/api/v1/internal/network/proxy/nodes/register", proxyHandler.RegisterNode)
		r.Post("/api/v1/internal/network/proxy/sessions/report", proxyHandler.ReportSession)
		r.Post("/api/v1/internal/network/proxy/sessions/commands", proxyHandler.Commands)
		r.Post("/api/v1/internal/network/proxy/sessions/applied", proxyHandler.ApplyBindings)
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
	r.Get("/api/v1/finance/catalog", paymentsHandler.FinanceCatalog)
	r.Post("/api/v1/finance/subtotal", paymentsHandler.FinanceSubtotal)
	r.Get("/api/v1/payment-methods", paymentsHandler.ListPaymentMethods)
	r.Post("/api/v1/crypto/webhook", paymentsHandler.CryptoWebhook)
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
			r.Use(requireAuthMiddleware, paymentsHandler.SectionMiddleware("email_view"))
			emailAdmin.Routes(r, paymentsHandler.SectionMiddleware)
		})
	}
	if emailAdmin != nil {
		r.Route("/api/v1/me/email-notifications", func(r chi.Router) {
			r.Use(requireAuthMiddleware)
			r.Get("/preferences", emailAdmin.Preferences)
			r.Patch("/preferences/{code}", emailAdmin.SetPreference)
		})
	}
	r.With(requireAuthMiddleware).Get("/api/v1/admin/finance/report", paymentsHandler.FinanceReport)
	r.With(requireAuthMiddleware).Get("/api/v1/admin/finance/{resource}", paymentsHandler.FinanceAdmin)
	r.With(requireAuthMiddleware).Put("/api/v1/admin/finance/{resource}", paymentsHandler.FinanceAdmin)
	r.Route("/api/v1/admin/plans", func(r chi.Router) {
		r.Use(requireAuthMiddleware)

		r.With(paymentsHandler.SectionMiddleware("plans_view")).Get("/", plansHandler.AdminList)
		r.With(paymentsHandler.SectionMiddleware("plans_save")).Put("/", plansHandler.AdminSave)
		r.With(paymentsHandler.SectionMiddleware("plans_retire")).Delete("/{code}", plansHandler.AdminRetire)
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
		r.Post("/api/v1/internal/network/edge-selection", dnsRegistryHandler.SelectEdge)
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
		dnsDomainsHandler.Routes(r, paymentsHandler.SectionMiddleware)
	})
	r.Route("/api/v1/admin/network", func(r chi.Router) {
		r.Use(requireAuthMiddleware)
		monitor := r.With(paymentsHandler.SectionMiddleware(payments.PermissionNetworkMonitor))

		if proxyHandler != nil {
			r.With(paymentsHandler.SectionMiddleware("proxy_view")).Get("/proxy/nodes", proxyHandler.AdminNodes)
			r.With(paymentsHandler.SectionMiddleware("proxy_view")).Get("/proxy/authorizations", proxyHandler.AdminIPAuthorizations)
			r.With(paymentsHandler.SectionMiddleware("proxy_update")).Put("/proxy/nodes/{nodeID}", proxyHandler.AdminUpdateNode)
			r.With(paymentsHandler.SectionMiddleware("proxy_revoke")).Delete("/proxy/authorizations/{authorizationID}", proxyHandler.AdminRevokeIP)
		}
		if ledger != nil {
			monitor.Get("/usage/holds", ledger.Holds)
			r.With(paymentsHandler.SectionMiddleware("usage_reconcile")).Post("/usage/reconcile", ledger.ReconcileUsage)
		}

		monitor.Get("/ip-reservations", entitlementHandler.AdminFindIPReservation)
		r.With(paymentsHandler.SectionMiddleware("lifecycle_manage")).Get("/connection-lifecycle", dnsRegistryHandler.ConnectionLifecycle)
		r.With(paymentsHandler.SectionMiddleware("lifecycle_manage")).Put("/connection-lifecycle", dnsRegistryHandler.ConnectionLifecycle)
		r.With(paymentsHandler.SectionMiddleware("ip_release")).Delete("/ip-reservations/{reservationID}", entitlementHandler.AdminReleaseIPReservation)
		monitor.Get("/dns-controls", dnsRegistryHandler.AdminNodes)
		r.With(paymentsHandler.SectionMiddleware("dns_view")).Get("/dns-queries", dnsRegistryHandler.AdminDNSQueries)
		r.With(paymentsHandler.SectionMiddleware("dns_clear")).Delete("/dns-queries", dnsRegistryHandler.AdminClearDNSQueries)
		nodeStatus := func(w http.ResponseWriter, req *http.Request) {
			permission := payments.PermissionNetworkMonitor
			if req.Method == http.MethodPut {
				permission = "nodes_delete"
			}
			if chi.URLParam(req, "type") == "proxy" {
				permission = "proxy_view"
				if req.Method == http.MethodPut {
					permission = "proxy_update"
				}
			}
			paymentsHandler.SectionMiddleware(permission)(http.HandlerFunc(dnsRegistryHandler.NodeStatus)).ServeHTTP(w, req)
		}
		r.Get("/nodes/{type}/{id}/status", nodeStatus)
		r.Put("/nodes/{type}/{id}/status", nodeStatus)
		monitor.Get("/node-lifecycle", dnsRegistryHandler.LifecycleVersion)
  monitor.Get("/agents", dnsRegistryHandler.AdminAgents)
		if onlineHandler != nil {
			online := onlineHandler
			r.With(paymentsHandler.SectionMiddleware("sessions_view")).Get("/sessions", online.ListSessions)
			r.With(paymentsHandler.SectionMiddleware("sessions_disconnect")).Post("/sessions/{sessionID}/disconnect", online.Disconnect)
			r.With(paymentsHandler.SectionMiddleware("sessions_disconnect")).Get("/disconnect-commands/{commandID}", online.CommandStatus)
		}
		r.With(paymentsHandler.SectionMiddleware("nodes_delete")).Delete("/nodes/{type}/{id}", dnsRegistryHandler.AdminRemoveNode)
		r.With(paymentsHandler.SectionMiddleware(payments.PermissionNetworkMonitor, "domains_view")).Get("/route-agent-ips", routeInventoryHandler.AdminInventory)
		r.Group(func(r chi.Router) {
			r.With(paymentsHandler.SectionMiddleware("domains_view")).Get("/domains", dnsRegistryHandler.AdminPolicies)
			r.With(paymentsHandler.SectionMiddleware("protection_view")).Get("/content-protection", content.Status)
			r.With(paymentsHandler.SectionMiddleware("protection_manage")).Put("/content-protection/settings", content.Change("settings"))
			r.With(paymentsHandler.SectionMiddleware("protection_manage")).Put("/content-protection/source", content.Change("source"))
			r.With(paymentsHandler.SectionMiddleware("protection_manage")).Post("/content-protection/sync", content.Change("sync"))
			r.With(paymentsHandler.SectionMiddleware("protection_manage")).Post("/content-protection/rollback", content.Change("rollback"))
			r.With(paymentsHandler.SectionMiddleware("blocked_manage")).Get("/proxy-blocked-networks", dnsRegistryHandler.AdminProxyBlockedNetworks)
			r.With(paymentsHandler.SectionMiddleware("blocked_manage")).Put("/proxy-blocked-networks", dnsRegistryHandler.AdminProxyBlockedNetworks)
			r.With(paymentsHandler.SectionMiddleware("domains_save")).Put("/domains", dnsRegistryHandler.PutPolicy)
			r.With(paymentsHandler.SectionMiddleware("domains_save")).Put("/gaming-dns-strategy", dnsRegistryHandler.PutGamingStrategy)
			r.With(paymentsHandler.SectionMiddleware("domains_save")).Put("/edge-settings", dnsRegistryHandler.PutEdgeSettings)
			r.With(paymentsHandler.SectionMiddleware("domains_delete")).Delete("/domains/{domain}", dnsRegistryHandler.DeletePolicy)
		})
	})

	r.Route("/api/v1/admin/starter-policies", func(r chi.Router) {
		r.Use(requireAuthMiddleware)

		admin := subscriptionsHandler.AdminStarterPolicies()
		r.With(paymentsHandler.SectionMiddleware("starter_view")).Get("/", admin.List)
		r.With(paymentsHandler.SectionMiddleware("starter_create")).Post("/", admin.Create)
		r.With(paymentsHandler.SectionMiddleware("starter_update")).Patch("/{policyID}", admin.SetEnabled)
	})

	// Rate-limit password verification separately for each authenticated caller.
	resetLimiter := security.NewRateLimiter(5, time.Minute)
	r.With(requireAuthMiddleware).Get("/api/v1/admin/factory-reset", paymentsHandler.FactoryResetPreview)
	r.With(requireAuthMiddleware, paymentsHandler.AccessAdminMiddleware, resetLimiter.Middleware(func(r *http.Request) string {
		id, _ := requestcontext.UserID(r.Context())
		return id.String()
	})).Post("/api/v1/admin/factory-reset", paymentsHandler.FactoryReset)

	r.Route("/api/v1/admin/access", func(r chi.Router) {
		r.Use(requireAuthMiddleware)
		r.Get("/me", paymentsHandler.AdminCapabilities)
		r.Get("/operations", paymentsHandler.Operations(func() time.Duration { return dnsRegistryHandler.HealthTTL() }))
		r.Put("/operations/reads", paymentsHandler.ReadOperations)
		r.Get("/permissions", paymentsHandler.ListAdminPermissions)
		r.Get("/users", paymentsHandler.AdminUsers)
		r.Patch("/users/{userID}/status", paymentsHandler.AdminUpdateUserStatus)
		r.Get("/orders", paymentsHandler.AdminOrders)
		r.Put("/users/{userID}/permissions", paymentsHandler.UpdateAdminPermission)
		r.Put("/users/{userID}/permissions/{permission}", paymentsHandler.UpdateAdminPermission)
	})

	contacts := r.With(requireAuthMiddleware)
	contacts.With(paymentsHandler.SectionMiddleware("contacts_view")).Get("/api/v1/admin/contact-messages", supportHandler.AdminContactMessages)
	contacts.With(paymentsHandler.SectionMiddleware("contacts_update")).Patch("/api/v1/admin/contact-messages/{id}/status", supportHandler.ContactStatus)
	r.Route("/api/v1/admin/payment-reviews", func(r chi.Router) {
		r.Use(requireAuthMiddleware)
		r.Get("/discounts", paymentsHandler.AdminListDiscounts)
		r.Get("/discounts/customers", paymentsHandler.AdminDiscountCustomers)
		r.Post("/discounts", paymentsHandler.AdminCreateDiscount)
		r.Post("/discounts/{discountID}/disable", paymentsHandler.AdminDisableDiscount)
		r.Post("/discounts/{discountID}/send-email", paymentsHandler.AdminSendDiscountEmail)
		r.Get("/cards", paymentsHandler.AdminListPaymentCards)
		r.Put("/methods/{method}", paymentsHandler.AdminSetPaymentMethod)
		r.Get("/crypto/config", paymentsHandler.CryptoConfig)
		r.Put("/crypto/config", paymentsHandler.CryptoConfig)
		r.Post("/crypto/test", paymentsHandler.CryptoConfig)
		r.Get("/crypto", paymentsHandler.CryptoAdmin)
		r.Post("/crypto/{id}/reconcile", paymentsHandler.CryptoAdmin)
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
		r.Use(requireAuthMiddleware)
		r.With(paymentsHandler.SectionMiddleware("tickets_view")).Get("/tickets", supportHandler.AdminList)
		r.With(paymentsHandler.SectionMiddleware("tickets_view")).Get("/tickets/{ticketID}", supportHandler.AdminDetail)
		r.With(paymentsHandler.SectionMiddleware("tickets_reply")).Post("/tickets/{ticketID}/messages", supportHandler.AdminMessage)
		r.With(paymentsHandler.SectionMiddleware("tickets_status")).Patch("/tickets/{ticketID}/status", supportHandler.AdminStatus)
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
		r.Use(requireAuthMiddleware)
		r.With(paymentsHandler.SectionMiddleware("auth_view")).Get("/settings", googleHandler.AdminSettings)
		r.With(paymentsHandler.SectionMiddleware("auth_update")).Put("/settings", googleHandler.UpdateSettings)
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
		r.Get("/finance/preference", paymentsHandler.FinancePreference)
		r.Put("/finance/preference", paymentsHandler.FinancePreference)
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
		r.Post("/checkout/finance", paymentsHandler.FinanceQuote)
		r.Post("/checkout/finance/{quoteID}/start", paymentsHandler.StartTransfer)
		r.Post("/checkout/discount-quote", paymentsHandler.BasketDiscountQuote)
		r.Post("/checkout/crypto", paymentsHandler.CryptoCreate)
		r.Get("/checkout/crypto/{id}", paymentsHandler.CryptoStatus)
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
