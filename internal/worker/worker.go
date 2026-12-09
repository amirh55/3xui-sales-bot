package worker

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/amirh55/3xui-sales-bot/internal/store"
)

type Notifier interface {
	NotifyUser(chatID int64, text string)
}

func Start(ctx context.Context, st *store.Store, backupDir, receiptsDir string, notifier Notifier) {
	ticker := time.NewTicker(10 * time.Minute)
	go func() {
		defer ticker.Stop()
		runCycle(ctx, st, backupDir, receiptsDir, notifier)
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				runCycle(ctx, st, backupDir, receiptsDir, notifier)
			}
		}
	}()
}

func runCycle(ctx context.Context, st *store.Store, backupDir, receiptsDir string, notifier Notifier) {
	// 1. Renewal Reminders & Payment Follow-ups
	if notifier != nil {
		due, err := st.DueRenewalAccounts(ctx, time.Now().UTC().UnixMilli())
		if err == nil {
			for _, item := range due {
				var msg string
				if item.DaysLeft == 0 {
					msg = fmt.Sprintf("⏰ اشتراک %s منقضی شده است. برای تمدید سریع به بخش «سرویس‌های من» بروید.", item.Account.Username)
				} else {
					exp := time.UnixMilli(item.Account.ExpiryMS).Format("2006-01-02 15:04")
					msg = fmt.Sprintf("🔔 یادآوری تمدید: اشتراک %s تا %s منقضی می‌شود (حدود %d روز باقی مانده). برای تمدید به «سرویس‌های من» مراجعه کنید.", item.Account.Username, exp, item.DaysLeft)
				}
				notifier.NotifyUser(item.Account.TelegramID, msg)
				_ = st.MarkRenewalReminderSent(ctx, item.Account.ID, item.ReminderKey)
			}
		}

		followups, err := st.DuePaymentFollowups(ctx)
		if err == nil {
			for _, o := range followups {
				msg := fmt.Sprintf("💬 یادآوری سفارش #%d (%s - %d تومان): اگر پرداخت را انجام داده‌اید، رسید را ارسال یا از روش‌های پرداخت اقدام کنید.", o.ID, o.Username, o.Price)
				notifier.NotifyUser(o.TelegramID, msg)
				_ = st.MarkOrderFollowupSent(ctx, o.ID)
			}
		}
	}

	// 2. Daily SQLite Backup
	if backupDir != "" {
		_ = os.MkdirAll(backupDir, 0o755)
		dest := filepath.Join(backupDir, fmt.Sprintf("bot-%s.sqlite3", time.Now().Format("20060102")))
		if _, err := os.Stat(dest); os.IsNotExist(err) {
			if err := st.BackupSnapshot(ctx, dest); err != nil {
				log.Printf("auto backup error: %v", err)
			} else {
				log.Printf("auto backup created: %s", dest)
			}
		}
	}

	// 3. Delete receipt images older than 30 days
	if receiptsDir != "" {
		entries, err := os.ReadDir(receiptsDir)
		if err == nil {
			cutoff := time.Now().Add(-30 * 24 * time.Hour)
			for _, e := range entries {
				if e.IsDir() {
					continue
				}
				if info, err := e.Info(); err == nil && info.ModTime().Before(cutoff) {
					_ = os.Remove(filepath.Join(receiptsDir, e.Name()))
				}
			}
		}
	}
}
