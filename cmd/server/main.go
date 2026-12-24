package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"quick/internal/aisummary"
	"quick/internal/clustering"
	"quick/internal/config"
	"quick/internal/database"
	"quick/internal/handlers"
	"quick/internal/newsletter"
	"quick/internal/router"
	"quick/internal/worker"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	cfg := config.Load()
	clustering.ConfigureVector(clustering.VectorOptions{
		Enabled:     cfg.ClusterVectorEnabled,
		MaxDistance: cfg.ClusterVectorMaxDistance,
		MinTokens:   cfg.ClusterVectorMinTokens,
		IVFFlatList: cfg.ClusterVectorIVFFlatList,
	})

	db, err := database.New(cfg)
	if err != nil {
		log.Fatalf("connect database: %v", err)
	}

	appliedMigrations, err := database.Migrate(db)
	if err != nil {
		log.Fatalf("migrate database: %v", err)
	}
	if len(appliedMigrations) > 0 {
		log.Printf("database migrations applied: %v", appliedMigrations)
	}
	if cfg.ClusterVectorEnabled {
		if err := clustering.EnsureVectorSchema(db); err != nil {
			log.Printf("pgvector unavailable, fallback to rule-based clustering: %v", err)
		}
	} else {
		log.Printf("vector clustering is disabled by CLUSTER_VECTOR_ENABLED")
	}

	var summaryClient *aisummary.Client
	if cfg.AISummaryEnabled {
		summaryClient = aisummary.NewClient(aisummary.Options{
			BaseURL:         cfg.AISummaryBaseURL,
			APIKey:          cfg.AISummaryAPIKey,
			Model:           cfg.AISummaryModel,
			Timeout:         time.Duration(cfg.AISummaryTimeoutSec) * time.Second,
			MaxInputChars:   cfg.AISummaryMaxInputChars,
			MaxOutputTokens: cfg.AISummaryMaxOutputTokens,
			APIStyle:        cfg.AISummaryAPIStyle,
			APIKeyHeader:    cfg.AISummaryAPIKeyHeader,
			APIKeyPrefix:    cfg.AISummaryAPIKeyPrefix,
			ThinkingMode:    cfg.AISummaryThinkingMode,
		})
		if summaryClient == nil {
			log.Println("ai summary is enabled but not fully configured; endpoint will return 503")
		}
	}

	rssWorker := worker.NewRSSWorker(db, worker.RSSWorkerOptions{
		NGAPassportUID:     cfg.NGAPassportUID,
		NGAPassportCID:     cfg.NGAPassportCID,
		TickSec:            cfg.WorkerTickSec,
		FetchConcurrency:   cfg.WorkerFetchConcurrency,
		RequestRetries:     cfg.WorkerRequestRetries,
		RetryBaseSec:       cfg.WorkerRetryBaseSec,
		BackoffMaxFactor:   cfg.WorkerBackoffMaxFactor,
		UserAgent:          cfg.WorkerUserAgent,
		DebugHTTP:          cfg.WorkerDebugHTTP,
		DebugHosts:         cfg.WorkerDebugHosts,
		BatchSummaryClient: summaryClient,
	})
	go rssWorker.Start(ctx)

	briefingScheduler := handlers.NewFeedBriefingScheduler(db, summaryClient, handlers.FeedBriefingSchedulerOptions{
		TickSec:           cfg.AutoAIBriefingTickSec,
		Limit:             cfg.AutoAIBriefingLimit,
		MaxSourcesPerTick: cfg.AutoAIBriefingMaxSourcesPerTick,
		MinNewArticles:    cfg.AutoAIBriefingMinNewArticles,
		DedupWindowHours:  cfg.AutoAIBriefingDedupWindowHours,
		MinReplyDelta:     cfg.AutoAIBriefingMinReplyDelta,
		Timezone:          cfg.AutoAIBriefingTimezone,
		DailyTime:         cfg.AutoAIBriefingDailyTime,
		BlockedWindows:    cfg.AutoAIBriefingBlockedWindows,
	})
	go briefingScheduler.Start(ctx)
	go handlers.TranslateRecentTitles(ctx, db, summaryClient)

	articleOptions := handlers.ArticleHandlerOptions{
		RSSHubBaseURL:             cfg.RSSHubBaseURL,
		NGAPassportUID:            cfg.NGAPassportUID,
		NGAPassportCID:            cfg.NGAPassportCID,
		ExternalFetchEnabled:      cfg.ExternalFetchEnabled,
		ExternalFetchEnabledSet:   true,
		ExternalFetchAllowedHosts: cfg.ExternalFetchAllowedHosts,
		ExternalFetchCacheTTL:     time.Duration(cfg.ExternalFetchCacheTTLMin) * time.Minute,
		ExternalFetchFailureTTL:   time.Duration(cfg.ExternalFetchFailureTTLMin) * time.Minute,
		ExternalFetchMaxBodyBytes: int64(cfg.ExternalFetchMaxBodyKB) * 1024,
		ExternalFetchDailyReqMax:  cfg.ExternalFetchDailyRequestLimit,
		ExternalFetchDailyByteMax: int64(cfg.ExternalFetchDailyByteLimitMB) * 1024 * 1024,
	}

	engine := router.New(
		db,
		rssWorker,
		cfg.WorkerBackoffMaxFactor,
		cfg.RSSHubBaseURL,
		summaryClient,
		articleOptions,
		cfg.AdminAuthEnabled,
		cfg.AdminToken,
		cfg.AdminUsername,
		cfg.AdminPassword,
		cfg.FeedBriefingRateLimitPerHour,
		cfg.FeedBriefingCooldownSec,
		cfg.AutoAIBriefingTimezone,
	)
	if cfg.MCPAPIKey != "" && (len(cfg.MCPAPIKey) < 32 || cfg.MCPAPIKey == cfg.AdminToken) {
		log.Fatal("MCP_API_KEY must have at least 32 characters and differ from ADMIN_TOKEN")
	}
	router.RegisterSourceMCP(engine, db, cfg.RSSHubBaseURL, cfg.MCPAPIKey)
	if cfg.AdminAuthEnabled && strings.TrimSpace(cfg.AdminToken) != "" {
		inboxToken := cfg.NewsletterInboundToken
		if inboxToken == cfg.AdminToken || inboxToken == cfg.MCPAPIKey {
			inboxToken = ""
		}
		inbox := newsletter.NewInbox(db, summaryClient, cfg.NewsletterAddress, inboxToken)
		router.RegisterNewsletterInbox(engine, inbox, cfg.AdminToken)
		go inbox.Start(ctx)
	}
	go handlers.BackfillArticleHighlights(ctx, db)
	server := &http.Server{
		Addr:              ":" + cfg.ServerPort,
		Handler:           engine,
		ReadTimeout:       15 * time.Second,
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    1 << 20,
	}

	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdownCtx); err != nil {
			log.Printf("http shutdown error: %v", err)
		}
	}()

	log.Printf("server listening on http://localhost:%s", cfg.ServerPort)
	if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatalf("server exited: %v", err)
	}
}
