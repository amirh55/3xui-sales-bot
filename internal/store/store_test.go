package store

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/amirh55/3xui-sales-bot/internal/config"
)

func TestStoreLifecycle(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "bot.sqlite3")
	st, err := Open(dbPath, []config.DefaultPlan{
		{Code: "vless-1m", Title: "VLESS 1M", Protocol: "vless", VolumeGB: 20, Months: 1, Price: 120000, Inbound: 1},
	})
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer st.Close()

	ctx := context.Background()
	if err := st.UpsertUser(ctx, 1001, "ali", "Ali"); err != nil {
		t.Fatalf("UpsertUser failed: %v", err)
	}
	plans, err := st.ListPlans(ctx, true)
	if err != nil || len(plans) != 1 {
		t.Fatalf("expected 1 seeded plan, got %d err=%v", len(plans), err)
	}
	oid, err := st.CreateOrder(ctx, 1001, &plans[0], "ali_vpn")
	if err != nil {
		t.Fatalf("CreateOrder failed: %v", err)
	}
	if err := st.AttachReceipt(ctx, oid, 1001, "file_123"); err != nil {
		t.Fatalf("AttachReceipt failed: %v", err)
	}
	pending, err := st.ListPendingOrders(ctx)
	if err != nil || len(pending) != 1 {
		t.Fatalf("expected 1 pending order, got %d err=%v", len(pending), err)
	}
	if _, err := st.CreateAccount(ctx, Account{
		TelegramID:    1001,
		OrderID:       oid,
		InboundID:     1,
		Protocol:      "vless",
		Username:      "ali_vpn",
		PanelIdentity: "uuid-1",
		Credential:    "uuid-1",
		SubID:         "sub1",
		VolumeGB:      20,
		ExpiryMS:      9999999999999,
	}); err != nil {
		t.Fatalf("CreateAccount failed: %v", err)
	}
	_ = st.SetOrderStatus(ctx, oid, "paid")

	stats, err := st.GetStats(ctx)
	if err != nil || stats.UsersCount != 1 || stats.ActiveAccs != 1 || stats.PaidOrders != 1 || stats.TotalRevenue != 120000 {
		t.Fatalf("unexpected stats: %+v err=%v", stats, err)
	}
}
