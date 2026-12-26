package main

import (
	"backend/internal/auth"
	"backend/internal/bootstrap"
	"backend/internal/config"
	"backend/internal/contentprotection"
	"backend/internal/dashboard"
	"backend/internal/database"
	"backend/internal/dnsdomains"
	"backend/internal/dnsregistry"
	"backend/internal/email"
	"backend/internal/emailnotifications"
	"backend/internal/httpserver"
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
	"context"
	"encoding/json"
	"errors"
	"flag"
	"github.com/google/uuid"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	slog.SetDefault(logger)

	configFile := flag.String("config", "config.yml", "path to configuration file")
	flag.Parse()

	cfg, err := config.Load(*configFile)
	if err != nil {
		logger.Error("failed to load configuration", "error", err)
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	db, err := database.NewPostgres(ctx, cfg)
	if err != nil {
		logger.Error("failed to connect to database", "error", err)
		os.Exit(1)
	}
	defer db.Close()
	holdPolicy, err := proxycredentials.LoadHoldPolicy()
	if err != nil {
		logger.Error(err.Error())
		os.Exit(1)
	}
	for _, key := range []string{"WRAPLINK_REQUIRE_SHARED_EDGE_QUOTA", "WRAPLINK_SHARED_ALLOCATIONS_ENABLED", "WRAPLINK_NETWORK_SESSIONS_ENABLED"} {
		if v, ok := os.LookupEnv(key); ok && v != "true" && v != "false" {
			logger.Error("expected true or false", "setting", key)
			os.Exit(1)
		}
	}
	if os.Getenv("WRAPLINK_REQUIRE_SHARED_EDGE_QUOTA") == "true" && (os.Getenv("WRAPLINK_SHARED_ALLOCATIONS_ENABLED") != "true" || os.Getenv("WRAPLINK_NETWORK_SESSIONS_ENABLED") != "true" || len(strings.TrimSpace(cfg.Network.ControlSyncKey)) < 32) {
		logger.Error("strict edge quota requires shared allocations, network sessions and a 32+ character network control key")
		os.Exit(1)
	}
	go (proxycredentials.Store{DB: db}).WatchHolds(ctx, holdPolicy)
	go slackreport.Run(ctx, db, logger)

	if err := bootstrap.EnsureDefaultAdmin(ctx, db, logger); err != nil {
		logger.Error("failed to bootstrap administrator", "error", err)
		os.Exit(1)
	}

	if err := bootstrap.EnsureRequiredData(ctx, db, logger); err != nil {
		logger.Error("failed to bootstrap required data", "error", err)
		os.Exit(1)
	}

	// Remove abandoned, unverified registrations in small transactions.
	// Fail closed if unexpected foreign keys prevent deletion; never cascade.
	go func() {
		ticker := time.NewTicker(time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				cleanupCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
				count, err := auth.CleanupPendingRegistrations(cleanupCtx, db, 7*24*time.Hour)
				cancel()
				if err != nil {
					logger.Warn("pending registration cleanup failed", "error", err)
				} else if count > 0 {
					logger.Info("expired pending registrations removed", "count", count)
				}
			}
		}
	}()

	// Retry route allocation independently of agent heartbeats. A transient
	// upstream DNS failure must not leave an otherwise healthy route waiting
	// indefinitely until another inventory registration occurs.
	go func() {
		reconcile := func() {
			runCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
			defer cancel()
			if err := routeinventory.Reconcile(runCtx, db, cfg.Network.ControlNodeOfflineAfter, cfg.Network.DNSControlURL, cfg.Network.DNSControlToken); err != nil {
				logger.Warn("route reconciliation failed", "error", err)
			}
		}
		reconcile() // recover existing unassigned policies after backend restart
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				reconcile()
			}
		}
	}()

	cors := security.NewCORS(cfg.CORS.AllowedOrigins)
	trustedProxy, err := security.NewTrustedProxy(cfg.Server.TrustedProxies)
	if err != nil {
		logger.Error("invalid trusted proxy configuration", "error", err)
		os.Exit(1)
	}

	var emailSender email.Sender
	if strings.TrimSpace(os.Getenv("SMTP_HOST")) != "" {
		port := 587
		if raw := os.Getenv("SMTP_PORT"); raw != "" {
			parsed, err := strconv.Atoi(raw)
			if err != nil {
				logger.Error("invalid SMTP_PORT")
				os.Exit(1)
			}
			port = parsed
		}
		sender, err := email.NewSMTPSender(email.SMTPConfig{
			Host: os.Getenv("SMTP_HOST"), Port: port,
			Username: os.Getenv("SMTP_USERNAME"), Password: os.Getenv("SMTP_PASSWORD"),
			From: os.Getenv("SMTP_FROM"), FrontendURL: cfg.App.FrontendURL,
			AllowPlaintextInternal: os.Getenv("SMTP_ALLOW_PLAINTEXT_INTERNAL") == "true",
		})
		if err != nil {
			logger.Error("invalid SMTP configuration", "error", err)
			os.Exit(1)
		}
		emailSender = sender
	} else if strings.EqualFold(cfg.App.Environment, "production") {
		logger.Error("SMTP_HOST must be configured in production; refusing to log email verification tokens")
		os.Exit(1)
	} else {
		emailSender = email.NewLogSender(logger, cfg.App.FrontendURL)
	}

	// Optional user notification delivery is separate from authentication mail.
	var emailAdmin *emailnotifications.AdminHandler
	if os.Getenv("WRAPLINK_EMAIL_NOTIFICATIONS_ENABLED") == "true" {
		transport, ok := emailSender.(emailnotifications.Transport)
		if !ok {
			logger.Error("email notifications require SMTP transport")
			os.Exit(1)
		}
		interval := time.Minute
		if raw := os.Getenv("WRAPLINK_EMAIL_NOTIFICATIONS_SCAN_INTERVAL"); raw != "" {
			parsed, parseErr := time.ParseDuration(raw)
			if parseErr != nil || parsed < 10*time.Second {
				logger.Error("invalid email notification scan interval")
				os.Exit(1)
			}
			interval = parsed
		}
		store := emailnotifications.Store{DB: db}
		migrationCtx, cancelMigration := context.WithTimeout(ctx, 30*time.Second)
		migrationErr := store.Migrate(migrationCtx)
		cancelMigration()
		if migrationErr != nil {
			logger.Error("email notification migration failed", "error", migrationErr)
			os.Exit(1)
		}
		emailAdmin = &emailnotifications.AdminHandler{Store: store, Transport: transport}
		notificationCtx, cancelNotifications := context.WithCancel(ctx)
		waitNotifications := emailnotifications.Start(notificationCtx, store, emailnotifications.SubscriptionSender{Store: store, Transport: transport, FrontendURL: cfg.App.FrontendURL}, interval, logger)
		defer func() { cancelNotifications(); waitNotifications() }()
		logger.Info("email notification services started", "scan_interval", interval)
	}

	// Repositories.
	plansRepository := plans.NewRepository(db)
	subscriptionsRepository := subscriptions.NewRepository(db)
	paymentsRepository := payments.NewRepository(db)
	networkRepository := networkaccess.NewRepository(db)
	entitlementRepository := networkentitlement.NewRepository(db)
	userRepository := user.NewRepository(db)
	loginRepository := auth.NewLoginRepository(db)
	sessionRepository := auth.NewSessionRepository(db)
	passwordResetRepository := auth.NewPasswordResetRepository(db)
	passwordChangeRepository := auth.NewPasswordChangeRepository(db)

	// Runtime control-plane registry. dns-control nodes refresh this registry
	// periodically, so backend restarts recover without database state.
	dnsControlStore := dnsregistry.NewStore()

	// Services.
	tokenService := auth.NewTokenService(cfg)
	sessionService := auth.NewSessionService(db)
	loginService := auth.NewLoginService(loginRepository, tokenService, sessionService, cfg.Security)
	logoutService := auth.NewLogoutService(sessionRepository)
	resendVerificationService := auth.NewResendVerificationService(db)
	emailVerificationService := auth.NewEmailVerificationService(db)
	refreshService := auth.NewRefreshService(sessionService, tokenService, cfg.Security)
	registrationService := auth.NewRegistrationService(db, emailSender)
	meService := user.NewMeService(userRepository)
	passwordResetService := auth.NewPasswordResetService(userRepository, passwordResetRepository, emailSender)
	passwordChangeService := auth.NewPasswordChangeService(passwordChangeRepository)
	sessionManagementService := auth.NewSessionManagementService(sessionRepository)
	revokeOthersService := auth.NewRevokeOthersService(sessionRepository)
	subscriptionsService := subscriptions.NewService(subscriptionsRepository, plansRepository)
	paymentsService := payments.NewService(paymentsRepository)
	entitlementService := networkentitlement.NewService(entitlementRepository)

	connection := networkaccess.ConnectionDetails{
		DNSServers: append([]string(nil), cfg.Network.DNSServers...),
	}
	if strings.TrimSpace(cfg.Network.Proxy.Host) != "" {
		connection.Proxy = &networkaccess.ProxyConnection{
			Host:     cfg.Network.Proxy.Host,
			Port:     cfg.Network.Proxy.Port,
			Protocol: cfg.Network.Proxy.Protocol,
		}
	}
	networkService := networkaccess.NewService(
		networkRepository,
		connection,
		dnsControlStore,
		cfg.Network.ControlNodeOfflineAfter,
	)

	// Rate limiters.
	registrationRateLimiter := security.NewRateLimiter(5, 15*time.Minute)
	registrationGlobalLimiter := security.NewRateLimiter(100, time.Hour)
	resendVerificationEmailLimiter := security.NewRateLimiter(3, time.Hour)
	resendVerificationRateLimiter := security.NewRateLimiter(3, 15*time.Minute)
	passwordResetRateLimiter := security.NewRateLimiter(5, time.Minute)

	// Handlers.
	plansHandler := plans.NewHandler(plansRepository, logger)
	subscriptionsHandler := subscriptions.NewHandler(subscriptionsService)
	supportHandler := support.NewHandler(db)
	notificationsHandler := notifications.NewHandler(db)
	paymentsHandler := payments.NewHandler(paymentsService)
	go paymentsHandler.RunCrypto(ctx)
	if mailer, ok := emailSender.(interface {
		SendDiscountEmail(context.Context, string, string, string) error
	}); ok {
		paymentsHandler.SetDiscountMailer(mailer)
	}
	depositHandler := payments.NewDepositHandler(
		paymentsService,
		cfg.Payments.DevSettlementKey,
		cfg.App.Environment != "production",
	)
	networkHandler := networkaccess.NewHandler(networkService, cfg.Network.UsageIngestKey)
	dashboardHandler := dashboard.NewHandler(paymentsService, networkService, entitlementService)
	entitlementHandler := networkentitlement.NewHandler(
		entitlementService,
		trustedProxy,
		cfg.Network.ControlSyncKey,
	)
	dnsRegistryHandler := dnsregistry.NewHandler(
		dnsControlStore,
		cfg.Network.ControlSyncKey,
		cfg.Network.ControlNodeOfflineAfter,
		db,
	)
	dnsRegistryHandler.SetRouteDNSControl(cfg.Network.DNSControlURL, cfg.Network.DNSControlToken)
	go dnsRegistryHandler.RunSharedAllocationWorker(ctx)
	sources, err := contentprotection.ParseSources(os.Getenv("WRAPLINK_CONTENT_SOURCES"))
	if err != nil {
		logger.Error("invalid WRAPLINK_CONTENT_SOURCES")
		os.Exit(1)
	}
	content := &contentprotection.Service{DB: db, Key: cfg.Network.ControlSyncKey, Sources: sources}
	go content.Run(ctx)
	routeInventoryHandler := routeinventory.Handler{DB: db, ControlKey: cfg.Network.ControlSyncKey, OfflineAfter: cfg.Network.ControlNodeOfflineAfter, DNSControlURL: cfg.Network.DNSControlURL, DNSControlToken: cfg.Network.DNSControlToken}
	dnsDomainsHandler := &dnsdomains.Handler{Store: dnsdomains.Store{DB: db}, ControlKey: cfg.Network.ControlSyncKey}
	loginHandler := auth.NewLoginHandler(loginService, cfg.App.Environment == "production")
	googleHandler := auth.NewGoogleAuthHandler(db, loginService, logger, cfg.App.FrontendURL,
		os.Getenv("GOOGLE_OAUTH_CLIENT_ID"), os.Getenv("GOOGLE_OAUTH_CLIENT_SECRET"),
		os.Getenv("GOOGLE_OAUTH_REDIRECT_URI"), cfg.App.Environment == "production")
	if err := googleHandler.ConfigureHTTPProxy(os.Getenv("GOOGLE_OAUTH_PROXY_ENABLED"), os.Getenv("GOOGLE_OAUTH_PROXY_URL"), os.Getenv("GOOGLE_OAUTH_HTTP_TIMEOUT")); err != nil {
		logger.Error("invalid Google OAuth HTTP configuration", "error", err)
		os.Exit(1)
	}
	logoutHandler := auth.NewLogoutHandler(logoutService, cfg.App.Environment == "production")
	resendVerificationHandler := auth.NewResendVerificationHandler(resendVerificationService, resendVerificationEmailLimiter, emailSender)
	emailVerificationHandler := auth.NewEmailVerificationHandler(emailVerificationService)
	registerHandler := auth.NewRegisterHandler(registrationService)
	refreshHandler := auth.NewRefreshHandler(refreshService, cfg.App.Environment == "production")
	passwordResetHandler := auth.NewPasswordResetHandler(passwordResetService)
	meHandler := user.NewMeHandler(meService)
	accountDeleteHandler := auth.NewAccountDeleteHandler(db, cfg.App.Environment == "production")
	passwordChangeHandler := auth.NewPasswordChangeHandler(passwordChangeService, trustedProxy)
	sessionManagementHandler := auth.NewSessionManagementHandler(sessionManagementService)
	revokeOthersHandler := auth.NewRevokeOthersHandler(revokeOthersService)

	registrationIPMiddleware := registrationRateLimiter.Middleware(func(r *http.Request) string {
		ip := trustedProxy.ClientIP(r)
		if ip == nil {
			return "unknown"
		}
		return ip.String()
	})
	registrationRateLimitMiddleware := func(next http.Handler) http.Handler {
		return registrationGlobalLimiter.Middleware(func(*http.Request) string { return "global" })(
			registrationIPMiddleware(next),
		)
	}
	resendVerificationRateLimitMiddleware := resendVerificationRateLimiter.Middleware(func(r *http.Request) string {
		ip := trustedProxy.ClientIP(r)
		if ip == nil {
			return "unknown"
		}
		return ip.String()
	})
	passwordResetRateLimitMiddleware := passwordResetRateLimiter.Middleware(func(r *http.Request) string {
		ip := trustedProxy.ClientIP(r)
		if ip == nil {
			return "unknown"
		}
		return ip.String()
	})

	authMiddleware := auth.NewAuthMiddleware(tokenService, sessionService)
	requireAuthMiddleware := authMiddleware.Middleware

	onlineRepository, err := networksessions.NewRepository(db)
	if err != nil {
		logger.Error("failed to initialize network sessions", "error", err)
		os.Exit(1)
	}
	go onlineRepository.RunObservations(ctx, logger)
	onlineHandler := &networksessions.AdminHandler{Repository: onlineRepository, HeartbeatTTL: 45 * time.Second, ActorID: func(r *http.Request) (uuid.UUID, error) {
		id, ok := requestcontext.UserID(r.Context())
		if !ok {
			return uuid.Nil, errors.New("administrator identity missing")
		}
		return id, nil
	}}

	var proxyHandler *proxycredentials.Handler
	if os.Getenv("WRAPLINK_PROXY_ENABLED") == "true" {
		tokens := map[string]string{}
		if err := json.Unmarshal([]byte(os.Getenv("WRAPLINK_PROXY_NODE_TOKENS")), &tokens); err != nil || len(tokens) == 0 {
			logger.Error("invalid proxy node configuration")
			os.Exit(1)
		}
		seen := map[string]bool{}
		for id, token := range tokens {
			if strings.TrimSpace(id) == "" || len(token) < 32 || seen[token] {
				logger.Error("invalid or duplicate proxy node token")
				os.Exit(1)
			}
			seen[token] = true
		}
		endpoints := make([]proxycredentials.NodeEndpoint, 0, len(cfg.Network.ProxyNodes))
		advertised := make(map[string]bool, len(cfg.Network.ProxyNodes))
		for _, node := range cfg.Network.ProxyNodes {
			if _, ok := tokens[node.ID]; !ok || advertised[node.ID] || node.Host == "" || strings.ContainsAny(node.Host, " /@?#") || node.SOCKSPort < 1 || node.SOCKSPort > 65535 || node.HTTPSPort < 1 || node.HTTPSPort > 65535 || node.SOCKSPort == node.HTTPSPort || node.HTTPPort < 0 || node.HTTPPort > 65535 || node.HTTPPort == node.SOCKSPort || node.HTTPPort == node.HTTPSPort || !proxycredentials.ValidEndpointIPv4(node.PublicIPv4, node.HTTPPort) {
				logger.Error("invalid advertised proxy node")
				os.Exit(1)
			}
			advertised[node.ID] = true
			endpoints = append(endpoints, proxycredentials.NodeEndpoint{ID: node.ID, Host: node.Host, SOCKSPort: node.SOCKSPort, HTTPSPort: node.HTTPSPort, HTTPPort: node.HTTPPort, PublicIPv4: node.PublicIPv4})
		}
		proxyHandler = &proxycredentials.Handler{OfflineAfter: cfg.Network.ControlNodeOfflineAfter, Store: proxycredentials.Store{DB: db}, NodeTokens: tokens, Endpoints: endpoints}
	}
	router := httpserver.NewRouter(
		plansHandler,
		supportHandler,
		slackreport.NewAlertHandler(db),
		notificationsHandler,
		subscriptionsHandler,
		paymentsHandler,
		depositHandler,
		networkHandler,
		dashboardHandler,
		entitlementHandler,
		dnsRegistryHandler,
		content,
		routeInventoryHandler,
		dnsDomainsHandler,
		registerHandler,
		loginHandler,
		googleHandler,
		refreshHandler,
		logoutHandler,
		emailVerificationHandler,
		resendVerificationHandler,
		passwordResetHandler,
		meHandler,
		passwordChangeHandler,
		accountDeleteHandler,
		sessionManagementHandler,
		revokeOthersHandler,
		registrationRateLimitMiddleware,
		security.TurnstileMiddleware(trustedProxy),
		resendVerificationRateLimitMiddleware,
		requireAuthMiddleware,
		passwordResetRateLimitMiddleware,
		cors,
		logger,
		proxyHandler,
		emailAdmin,
		mailcenter.New(db),
		onlineHandler,
		&networksessions.AgentHandler{Repository: onlineRepository},
	)

	server := &http.Server{
		Addr:         cfg.HTTP.Host + ":" + cfg.HTTP.Port,
		Handler:      router,
		ReadTimeout:  cfg.HTTP.ReadTimeout,
		WriteTimeout: cfg.HTTP.WriteTimeout,
		IdleTimeout:  cfg.HTTP.IdleTimeout,
	}

	serverErr := make(chan error, 1)
	go func() {
		logger.Info("HTTP server started", "address", server.Addr)
		serverErr <- server.ListenAndServe()
	}()

	select {
	case err := <-serverErr:
		if !errors.Is(err, http.ErrServerClosed) {
			logger.Error("HTTP server failed", "error", err)
			os.Exit(1)
		}
	case <-ctx.Done():
		logger.Info("shutdown signal received")
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.HTTP.ShutdownTimeout)
	defer cancel()
	if err := server.Shutdown(shutdownCtx); err != nil {
		logger.Error("HTTP server shutdown failed", "error", err)
		os.Exit(1)
	}
	logger.Info("HTTP server stopped")
}
