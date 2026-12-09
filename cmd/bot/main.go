package main

import (
	"context"
	"log"
	"net/http"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/amirh55/3xui-sales-bot/internal/bot"
	"github.com/amirh55/3xui-sales-bot/internal/config"
	"github.com/amirh55/3xui-sales-bot/internal/oxapay"
	"github.com/amirh55/3xui-sales-bot/internal/store"
	"github.com/amirh55/3xui-sales-bot/internal/web"
	"github.com/amirh55/3xui-sales-bot/internal/worker"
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

	tgBot, err := bot.New(cfg, st, panel, oxa)
	if err != nil {
		log.Fatalf("telegram bot init error: %v", err)
	}

	receiptsDir := filepath.Join(filepath.Dir(cfg.DatabasePath), "receipts")
	worker.Start(ctx, st, cfg.BackupDir, receiptsDir, tgBot)

	webSrv := web.NewServer(cfg, st, panel, tgBot)
	srv := &http.Server{
		Addr:              cfg.WebListenAddr,
		Handler:           webSrv.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
	}
	go func() {
		log.Printf("Web admin panel listening on %s (user: %s)", cfg.WebListenAddr, cfg.WebAdminUser)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Printf("web server error: %v", err)
		}
	}()

	if err := tgBot.Run(ctx); err != nil {
		log.Fatalf("bot run error: %v", err)
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = srv.Shutdown(shutdownCtx)
}
