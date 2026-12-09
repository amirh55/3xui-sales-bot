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

func TestSingleLevelReferralAndGiftAccounting(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "ref.sqlite3"), nil)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	ctx := context.Background()
	// Existing user 100 starts without referrer, then later starts with ref_999 -> must stay 0
	_ = st.UpsertUserWithRef(ctx, 100, "u100", "U100", 0)
	_ = st.UpsertUserWithRef(ctx, 100, "u100", "U100", 999)
	if p, _ := st.ProcessReferralForPlanPurchase(ctx, 100, 1, 250000, 200000, 10); p != nil {
		t.Fatalf("existing user should not trigger referral payout: %+v", p)
	}

	// New user 200 invited by 100; user 300 invited by 200
	_ = st.UpsertUserWithRef(ctx, 200, "u200", "U200", 100)
	_ = st.UpsertUserWithRef(ctx, 300, "u300", "U300", 200)

	// 200's 1st purchase -> 100 gets 200k gift + 25k (10% of 250k)
	p1, err := st.ProcessReferralForPlanPurchase(ctx, 200, 10, 250000, 200000, 10)
	if err != nil || p1 == nil || p1.ReferrerID != 100 || p1.GiftAdded != 200000 || p1.CommAdded != 25000 {
		t.Fatalf("unexpected 1st payout: %+v err=%v", p1, err)
	}
	// 200's 2nd purchase -> 100 gets ONLY 10% (no second 200k gift)
	p2, _ := st.ProcessReferralForPlanPurchase(ctx, 200, 11, 250000, 200000, 10)
	if p2 == nil || p2.GiftAdded != 0 || p2.CommAdded != 25000 {
		t.Fatalf("unexpected 2nd payout: %+v", p2)
	}

	// 300's purchase -> ONLY 200 gets rewarded, 100 gets nothing (non-MLM)
	p3, _ := st.ProcessReferralForPlanPurchase(ctx, 300, 12, 100000, 200000, 10)
	if p3 == nil || p3.ReferrerID != 200 {
		t.Fatalf("expected direct referrer 200, got %+v", p3)
	}

	ws100, _ := st.GetWalletSummary(ctx, 100)
	if ws100.GiftBalance != 200000 || ws100.WithdrawableBalance != 50000 || ws100.InvitedCount != 1 {
		t.Fatalf("unexpected wallet summary for 100: %+v", ws100)
	}
}
