package main

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"os/signal"
	"syscall"
	"time"

	"github.com/amirh55/3xui-sales-bot/internal/bot"
	"github.com/amirh55/3xui-sales-bot/internal/config"
	"github.com/amirh55/3xui-sales-bot/internal/oxapay"
	"github.com/amirh55/3xui-sales-bot/internal/store"
	"github.com/amirh55/3xui-sales-bot/internal/xui"
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("config error: %v", err)
	}

	st, err := store.Open(cfg.DatabasePath, cfg.DefaultPlans)
	if err != nil {
		log.Fatalf("database error: %v", err)
	}
	defer st.Close()

	panel := xui.NewClientWithAuth(cfg.XUIBaseURL, cfg.XUIUsername, cfg.XUIPassword, cfg.XUIAPIToken, cfg.XUIVerifyTLS)
	oxa := oxapay.NewClient(cfg.OxaPayAPIKey, cfg.OxaPaySandbox, cfg.OxaPayFeeByPayer)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		stats, _ := st.GetStats(r.Context())
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status": "ok",
			"stats":  stats,
		})
	})

	srv := &http.Server{
		Addr:              cfg.WebListenAddr,
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}
	go func() {
		log.Printf("Health server listening on %s", cfg.WebListenAddr)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Printf("health server error: %v", err)
		}
	}()

	tgBot, err := bot.New(cfg, st, panel, oxa)
	if err != nil {
		log.Fatalf("telegram bot init error: %v", err)
	}

	if err := tgBot.Run(ctx); err != nil {
		log.Fatalf("bot run error: %v", err)
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = srv.Shutdown(shutdownCtx)
}
