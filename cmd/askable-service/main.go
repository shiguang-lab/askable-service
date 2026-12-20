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

	"github.com/shiguanglab/askable-service/internal/auth"
	"github.com/shiguanglab/askable-service/internal/billing"
	"github.com/shiguanglab/askable-service/internal/httpapi"
	"github.com/shiguanglab/askable-service/internal/release"
	"github.com/shiguanglab/askable-service/internal/store"
)

func main() {
	addr := envOr("ASKABLE_ADDR", ":8086")
	dataDir := envOr("ASKABLE_DATA_DIR", "./data")
	internalToken := os.Getenv("ASKABLE_INTERNAL_TOKEN")
	billingOrigin := envOr("ASKABLE_BILLING_ORIGIN", "https://billing.shiguanglab.com")
	billingToken := os.Getenv("ASKABLE_BILLING_INTERNAL_TOKEN")
	devPlan := strings.TrimSpace(os.Getenv("ASKABLE_DEV_PLAN"))
	githubRepo := envOr("ASKABLE_GITHUB_REPO", "shiguang-lab/Reqable")
	githubToken := os.Getenv("ASKABLE_GITHUB_TOKEN")

	st, err := store.Open(dataDir)
	if err != nil {
		log.Fatalf("open store: %v", err)
	}

	var plans billing.Lookup
	if devPlan != "" {
		plans = billing.StaticLookup{Tier: devPlan}
		log.Printf("askable-service: using ASKABLE_DEV_PLAN=%s", devPlan)
	} else {
		plans = billing.NewClient(billingOrigin, billingToken)
	}

	srv := httpapi.NewServer(st, auth.NewRSAVerifier(), plans, release.NewGitHubFeed(githubRepo, githubToken), internalToken)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	httpSrv := &http.Server{
		Addr:              addr,
		Handler:           srv,
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		<-ctx.Done()
		shutCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(shutCtx)
	}()

	log.Printf("askable-service listening on %s", addr)
	if err := httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatalf("server error: %v", err)
	}
}

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}
