package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

type DiscountCode struct {
	ID        int64
	Code      string
	Percent   int
	MaxUses   int
	UsedCount int
	ExpiresAt string
	Enabled   bool
	CreatedAt string
}

type DynamicService struct {
	ID            int64
	Code          string
	Title         string
	Protocol      string
	InboundID     int
	DurationDays  int
	PricePerGB    int64
	PriceUSDPerGB float64
	MinGB         int
	MaxGB         int
	LimitIP       int
	Enabled       bool
}

type Reseller struct {
	ID              int64
	TelegramID      int64
	Username        string
	PasswordHash    string
	Title           string
	WalletBalance   int64
	DiscountPercent int
	Enabled         bool
	CreatedAt       string
}

type GatewayConfig struct {
	Provider   string
	MerchantID string
	Enabled    bool
	Sandbox    bool
}

type GatewayPayment struct {
	ID          int64
	OrderID     int64
	Provider    string
	Token       string
	Authority   string
	AmountToman int64
	Status      string
	RefID       string
	CreatedAt   string
}

type SupportTicket struct {
	ID         int64
	TelegramID int64
	Subject    string
	Status     string
	Priority   string
	CreatedAt  string
	UpdatedAt  string
}

type SupportMessage struct {
	ID         int64
	TicketID   int64
	SenderRole string
	Message    string
	CreatedAt  string
}

type SupportMacro struct {
	ID    int64
	Title string
	Body  string
}

type StaffAdmin struct {
	ID           int64
	Username     string
	PasswordHash string
	Permissions  string
	Enabled      bool
	CreatedAt    string
}

func (s *Store) migrateFeatures(ctx context.Context) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS discount_codes (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			code TEXT NOT NULL UNIQUE,
			percent INTEGER NOT NULL,
			max_uses INTEGER NOT NULL DEFAULT 0,
			used_count INTEGER NOT NULL DEFAULT 0,
			expires_at TEXT NOT NULL DEFAULT '',
			enabled INTEGER NOT NULL DEFAULT 1,
			created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
		);`,
		`CREATE TABLE IF NOT EXISTS dynamic_services (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			code TEXT NOT NULL UNIQUE,
			title TEXT NOT NULL,
			protocol TEXT NOT NULL,
			inbound_id INTEGER NOT NULL,
			duration_days INTEGER NOT NULL DEFAULT 30,
			price_per_gb INTEGER NOT NULL,
			price_usd_per_gb REAL NOT NULL DEFAULT 0,
			min_gb INTEGER NOT NULL DEFAULT 1,
			max_gb INTEGER NOT NULL DEFAULT 500,
			limit_ip INTEGER NOT NULL DEFAULT 1,
			enabled INTEGER NOT NULL DEFAULT 1
		);`,
		`CREATE TABLE IF NOT EXISTS renewal_reminders (
			account_id INTEGER NOT NULL,
			reminder_key TEXT NOT NULL,
			sent_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
			PRIMARY KEY(account_id, reminder_key)
		);`,
		`CREATE TABLE IF NOT EXISTS wallet_transactions (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			telegram_id INTEGER NOT NULL,
			amount INTEGER NOT NULL,
			reason TEXT NOT NULL,
			created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
		);`,
		`CREATE TABLE IF NOT EXISTS resellers (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			telegram_id INTEGER NOT NULL DEFAULT 0,
			username TEXT NOT NULL UNIQUE,
			password_hash TEXT NOT NULL,
			title TEXT NOT NULL,
			wallet_balance INTEGER NOT NULL DEFAULT 0,
			discount_percent INTEGER NOT NULL DEFAULT 0,
			enabled INTEGER NOT NULL DEFAULT 1,
			created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
		);`,
		`CREATE TABLE IF NOT EXISTS gateway_configs (
			provider TEXT PRIMARY KEY,
			merchant_id TEXT NOT NULL DEFAULT '',
			enabled INTEGER NOT NULL DEFAULT 0,
			sandbox INTEGER NOT NULL DEFAULT 0,
			updated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
		);`,
		`CREATE TABLE IF NOT EXISTS gateway_payments (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			order_id INTEGER NOT NULL,
			provider TEXT NOT NULL,
			token TEXT NOT NULL UNIQUE,
			authority TEXT NOT NULL DEFAULT '',
			amount_toman INTEGER NOT NULL,
			status TEXT NOT NULL DEFAULT 'pending',
			ref_id TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
		);`,
		`CREATE TABLE IF NOT EXISTS support_tickets (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			telegram_id INTEGER NOT NULL,
			subject TEXT NOT NULL,
			status TEXT NOT NULL DEFAULT 'open',
			priority TEXT NOT NULL DEFAULT 'normal',
			created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
			updated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
		);`,
		`CREATE TABLE IF NOT EXISTS support_messages (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			ticket_id INTEGER NOT NULL,
			sender_role TEXT NOT NULL,
			message TEXT NOT NULL,
			created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
		);`,
		`CREATE TABLE IF NOT EXISTS support_macros (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			title TEXT NOT NULL,
			body TEXT NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS portal_tokens (
			token_hash TEXT PRIMARY KEY,
			telegram_id INTEGER NOT NULL,
			expires_at INTEGER NOT NULL,
			revoked INTEGER NOT NULL DEFAULT 0,
			created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
		);`,
		`CREATE TABLE IF NOT EXISTS staff_admins (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			username TEXT NOT NULL UNIQUE,
			password_hash TEXT NOT NULL,
			permissions TEXT NOT NULL DEFAULT 'orders,accounts,support',
			enabled INTEGER NOT NULL DEFAULT 1,
			created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
		);`,
	}
	for _, stmt := range stmts {
		if _, err := s.db.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	alters := []string{
		`ALTER TABLE users ADD COLUMN wallet_balance INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE users ADD COLUMN gift_balance INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE users ADD COLUMN referred_by INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE users ADD COLUMN referral_rewarded INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE wallet_transactions ADD COLUMN tx_type TEXT NOT NULL DEFAULT 'general'`,
		`ALTER TABLE plans ADD COLUMN inbound_ids TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE orders ADD COLUMN inbound_ids TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE orders ADD COLUMN discount_code TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE orders ADD COLUMN discount_amount INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE orders ADD COLUMN payment_method TEXT NOT NULL DEFAULT 'card'`,
		`ALTER TABLE orders ADD COLUMN followup_sent INTEGER NOT NULL DEFAULT 0`,
	}
	for _, q := range alters {
		_, _ = s.db.ExecContext(ctx, q)
	}
	return nil
}

func ParseInboundIDs(csv string, fallback int) []int {
	seen := make(map[int]bool)
	var out []int
	for _, part := range strings.Split(csv, ",") {
		if id, err := strconv.Atoi(strings.TrimSpace(part)); err == nil && id > 0 && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	if len(out) == 0 && fallback > 0 {
		out = append(out, fallback)
	}
	return out
}

// --- Discounts ---

func (s *Store) CreateDiscount(ctx context.Context, d DiscountCode) error {
	code := strings.ToUpper(strings.TrimSpace(d.Code))
	if code == "" || d.Percent <= 0 || d.Percent > 95 {
		return errors.New("کد تخفیف یا درصد نامعتبر است (۱ تا ۹۵)")
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO discount_codes (code, percent, max_uses, expires_at, enabled)
		VALUES (?, ?, ?, ?, 1)
	`, code, d.Percent, d.MaxUses, strings.TrimSpace(d.ExpiresAt))
	return err
}

func (s *Store) ListDiscounts(ctx context.Context) ([]DiscountCode, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, code, percent, max_uses, used_count, expires_at, enabled, created_at FROM discount_codes ORDER BY id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DiscountCode
	for rows.Next() {
		var d DiscountCode
		var en int
		if err := rows.Scan(&d.ID, &d.Code, &d.Percent, &d.MaxUses, &d.UsedCount, &d.ExpiresAt, &en, &d.CreatedAt); err != nil {
			return nil, err
		}
		d.Enabled = en != 0
		out = append(out, d)
	}
	return out, rows.Err()
}

func (s *Store) ToggleDiscount(ctx context.Context, id int64) error {
	_, err := s.db.ExecContext(ctx, `UPDATE discount_codes SET enabled = CASE WHEN enabled=1 THEN 0 ELSE 1 END WHERE id = ?`, id)
	return err
}

func (s *Store) DeleteDiscount(ctx context.Context, id int64) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM discount_codes WHERE id = ?`, id)
	return err
}

func (s *Store) ApplyDiscountToOrder(ctx context.Context, orderID int64, code string) (int64, int, error) {
	code = strings.ToUpper(strings.TrimSpace(code))
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, 0, err
	}
	defer tx.Rollback()

	var d DiscountCode
	var en int
	err = tx.QueryRowContext(ctx, `SELECT id, code, percent, max_uses, used_count, expires_at, enabled FROM discount_codes WHERE upper(code) = ?`, code).
		Scan(&d.ID, &d.Code, &d.Percent, &d.MaxUses, &d.UsedCount, &d.ExpiresAt, &en)
	if err != nil {
		return 0, 0, errors.New("کد تخفیف یافت نشد")
	}
	if en == 0 {
		return 0, 0, errors.New("کد تخفیف غیرفعال است")
	}
	if d.MaxUses > 0 && d.UsedCount >= d.MaxUses {
		return 0, 0, errors.New("سقف استفاده از این کد تخفیف پر شده است")
	}
	if d.ExpiresAt != "" {
		if t, err := time.Parse("2006-01-02", d.ExpiresAt); err == nil {
			if time.Now().After(t.Add(24 * time.Hour)) {
				return 0, 0, errors.New("کد تخفیف منقضی شده است")
			}
		}
	}

	var price int64
	var existingCode string
	if err := tx.QueryRowContext(ctx, `SELECT price, discount_code FROM orders WHERE id = ? AND status = 'awaiting_receipt'`, orderID).Scan(&price, &existingCode); err != nil {
		return 0, 0, errors.New("سفارش قابل تخفیف یافت نشد")
	}
	if existingCode != "" {
		return 0, 0, errors.New("قبلاً برای این سفارش کد تخفیف ثبت شده است")
	}

	discountAmt := price * int64(d.Percent) / 100
	newPrice := price - discountAmt
	if newPrice < 0 {
		newPrice = 0
	}
	if _, err := tx.ExecContext(ctx, `UPDATE orders SET price = ?, discount_code = ?, discount_amount = ? WHERE id = ?`, newPrice, d.Code, discountAmt, orderID); err != nil {
		return 0, 0, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE discount_codes SET used_count = used_count + 1 WHERE id = ?`, d.ID); err != nil {
		return 0, 0, err
	}
	return newPrice, d.Percent, tx.Commit()
}

// --- Dynamic Services (Custom Volume) ---

func (s *Store) CreateDynamicService(ctx context.Context, ds DynamicService) error {
	if ds.Code == "" {
		ds.Code = fmt.Sprintf("dyn-%d", time.Now().Unix()%100000)
	}
	if ds.MinGB <= 0 {
		ds.MinGB = 1
	}
	if ds.MaxGB < ds.MinGB {
		ds.MaxGB = 500
	}
	if ds.LimitIP <= 0 {
		ds.LimitIP = 1
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO dynamic_services (code, title, protocol, inbound_id, duration_days, price_per_gb, price_usd_per_gb, min_gb, max_gb, limit_ip, enabled)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1)
	`, ds.Code, ds.Title, strings.ToLower(ds.Protocol), ds.InboundID, ds.DurationDays, ds.PricePerGB, ds.PriceUSDPerGB, ds.MinGB, ds.MaxGB, ds.LimitIP)
	return err
}

func (s *Store) ListDynamicServices(ctx context.Context, onlyEnabled bool) ([]DynamicService, error) {
	q := `SELECT id, code, title, protocol, inbound_id, duration_days, price_per_gb, price_usd_per_gb, min_gb, max_gb, limit_ip, enabled FROM dynamic_services`
	if onlyEnabled {
		q += ` WHERE enabled = 1`
	}
	q += ` ORDER BY id DESC`
	rows, err := s.db.QueryContext(ctx, q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DynamicService
	for rows.Next() {
		var d DynamicService
		var en int
		if err := rows.Scan(&d.ID, &d.Code, &d.Title, &d.Protocol, &d.InboundID, &d.DurationDays, &d.PricePerGB, &d.PriceUSDPerGB, &d.MinGB, &d.MaxGB, &d.LimitIP, &en); err != nil {
			return nil, err
		}
		d.Enabled = en != 0
		out = append(out, d)
	}
	return out, rows.Err()
}

func (s *Store) GetDynamicService(ctx context.Context, id int64) (*DynamicService, error) {
	var d DynamicService
	var en int
	err := s.db.QueryRowContext(ctx, `
		SELECT id, code, title, protocol, inbound_id, duration_days, price_per_gb, price_usd_per_gb, min_gb, max_gb, limit_ip, enabled
		FROM dynamic_services WHERE id = ?
	`, id).Scan(&d.ID, &d.Code, &d.Title, &d.Protocol, &d.InboundID, &d.DurationDays, &d.PricePerGB, &d.PriceUSDPerGB, &d.MinGB, &d.MaxGB, &d.LimitIP, &en)
	if err != nil {
		return nil, err
	}
	d.Enabled = en != 0
	return &d, nil
}

func (s *Store) DeleteDynamicService(ctx context.Context, id int64) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM dynamic_services WHERE id = ?`, id)
	return err
}

func (s *Store) CreateCustomOrder(ctx context.Context, telegramID int64, ds *DynamicService, volumeGB int, username string) (int64, error) {
	price := int64(volumeGB) * ds.PricePerGB
	priceUSD := float64(volumeGB) * ds.PriceUSDPerGB
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO orders (telegram_id, plan_id, renewal_account_id, protocol, volume_gb, months, duration_days, limit_ip, price, price_usd, inbound_id, username, status)
		VALUES (?, 0, 0, ?, ?, 0, ?, ?, ?, ?, ?, ?, 'awaiting_receipt')
	`, telegramID, ds.Protocol, volumeGB, ds.DurationDays, ds.LimitIP, price, priceUSD, ds.InboundID, username)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// --- Wallet & Referrals ---

func (s *Store) SetReferredByIfNew(ctx context.Context, telegramID, referrerID int64) error {
	if telegramID == referrerID || referrerID <= 0 {
		return nil
	}
	_, err := s.db.ExecContext(ctx, `UPDATE users SET referred_by = ? WHERE telegram_id = ? AND referred_by = 0`, referrerID, telegramID)
	return err
}

type WalletSummary struct {
	WithdrawableBalance int64
	GiftBalance         int64
	TotalBalance        int64
	InvitedCount        int
}

func (s *Store) GetWalletSummary(ctx context.Context, telegramID int64) (WalletSummary, error) {
	var ws WalletSummary
	err := s.db.QueryRowContext(ctx, `SELECT wallet_balance, gift_balance FROM users WHERE telegram_id = ?`, telegramID).
		Scan(&ws.WithdrawableBalance, &ws.GiftBalance)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return ws, err
	}
	ws.TotalBalance = ws.WithdrawableBalance + ws.GiftBalance
	_ = s.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM users WHERE referred_by = ?`, telegramID).Scan(&ws.InvitedCount)
	return ws, nil
}

func (s *Store) GetWalletBalance(ctx context.Context, telegramID int64) (int64, error) {
	ws, err := s.GetWalletSummary(ctx, telegramID)
	return ws.TotalBalance, err
}

func (s *Store) CreditWallet(ctx context.Context, telegramID int64, amount int64, reason string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `UPDATE users SET wallet_balance = wallet_balance + ? WHERE telegram_id = ?`, amount, telegramID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO wallet_transactions (telegram_id, amount, tx_type, reason) VALUES (?, ?, 'topup', ?)`, telegramID, amount, reason); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) DebitWalletForOrder(ctx context.Context, telegramID, orderID, amount int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var withdrawable, gift int64
	if err := tx.QueryRowContext(ctx, `SELECT wallet_balance, gift_balance FROM users WHERE telegram_id = ?`, telegramID).Scan(&withdrawable, &gift); err != nil {
		return errors.New("کاربر یافت نشد")
	}
	if withdrawable+gift < amount {
		return errors.New("موجودی کیف پول کافی نیست")
	}

	// Deduct non-withdrawable gift balance first, then withdrawable wallet_balance
	fromGift := min(gift, amount)
	fromWallet := amount - fromGift

	if _, err := tx.ExecContext(ctx, `
		UPDATE users SET gift_balance = gift_balance - ?, wallet_balance = wallet_balance - ?
		WHERE telegram_id = ? AND gift_balance >= ? AND wallet_balance >= ?
	`, fromGift, fromWallet, telegramID, fromGift, fromWallet); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO wallet_transactions (telegram_id, amount, tx_type, reason) VALUES (?, ?, 'purchase_debit', ?)`, telegramID, -amount, fmt.Sprintf("پرداخت سفارش #%d (هدیه: %d | نقدی: %d)", orderID, fromGift, fromWallet)); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE orders SET payment_method = 'wallet', status = 'review' WHERE id = ?`, orderID); err != nil {
		return err
	}
	return tx.Commit()
}

type ReferralPayout struct {
	ReferrerID int64
	GiftAdded  int64
	CommAdded  int64
}

// ProcessReferralForPlanPurchase grants:
// 1. One-time 200,000 Toman non-withdrawable gift_balance on buyer's first paid plan order
// 2. 10% commission of paid price to direct referrer's wallet_balance on EVERY plan order (single-level, non-MLM).
func (s *Store) ProcessReferralForPlanPurchase(ctx context.Context, buyerID int64, orderID int64, paidPriceToman int64, giftAmount int64, commPercent int) (*ReferralPayout, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	var refID int64
	var rewarded int
	if err := tx.QueryRowContext(ctx, `SELECT referred_by, referral_rewarded FROM users WHERE telegram_id = ?`, buyerID).Scan(&refID, &rewarded); err != nil {
		return nil, nil
	}
	if refID <= 0 || refID == buyerID {
		return nil, nil
	}

	out := &ReferralPayout{ReferrerID: refID}

	if rewarded == 0 && giftAmount > 0 {
		if _, err := tx.ExecContext(ctx, `UPDATE users SET referral_rewarded = 1 WHERE telegram_id = ?`, buyerID); err != nil {
			return nil, err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE users SET gift_balance = gift_balance + ? WHERE telegram_id = ?`, giftAmount, refID); err != nil {
			return nil, err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO wallet_transactions (telegram_id, amount, tx_type, reason) VALUES (?, ?, 'gift_referral', ?)`, refID, giftAmount, fmt.Sprintf("هدیه غیرقابل برداشت دعوت کاربر %d", buyerID)); err != nil {
			return nil, err
		}
		out.GiftAdded = giftAmount
	}

	if commPercent > 0 && paidPriceToman > 0 {
		comm := paidPriceToman * int64(commPercent) / 100
		if comm > 0 {
			if _, err := tx.ExecContext(ctx, `UPDATE users SET wallet_balance = wallet_balance + ? WHERE telegram_id = ?`, comm, refID); err != nil {
				return nil, err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO wallet_transactions (telegram_id, amount, tx_type, reason) VALUES (?, ?, 'commission_10pct', ?)`, refID, comm, fmt.Sprintf("پورسانت %d%% سفارش #%d کاربر %d", commPercent, orderID, buyerID)); err != nil {
				return nil, err
			}
			out.CommAdded = comm
		}
	}

	if out.GiftAdded == 0 && out.CommAdded == 0 {
		return nil, nil
	}
	return out, tx.Commit()
}

// --- Renewal Reminders & Payment Followups ---

func (s *Store) DueRenewalAccounts(ctx context.Context, nowMS int64) ([]struct {
	Account     Account
	ReminderKey string
	DaysLeft    int
}, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, telegram_id, order_id, inbound_id, protocol, username, panel_identity, credential, sub_id, volume_gb, expiry_ms, status, created_at
		FROM accounts WHERE status = 'active' AND expiry_ms > 0 AND order_id > 0
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	const dayMS = int64(24 * 60 * 60 * 1000)
	var out []struct {
		Account     Account
		ReminderKey string
		DaysLeft    int
	}
	for rows.Next() {
		var a Account
		if err := rows.Scan(&a.ID, &a.TelegramID, &a.OrderID, &a.InboundID, &a.Protocol, &a.Username, &a.PanelIdentity, &a.Credential, &a.SubID, &a.VolumeGB, &a.ExpiryMS, &a.Status, &a.CreatedAt); err != nil {
			return nil, err
		}
		rem := a.ExpiryMS - nowMS
		var key string
		var daysLeft int
		if rem <= 0 && rem > -7*dayMS {
			key = fmt.Sprintf("expired:%d", a.ExpiryMS)
			daysLeft = 0
		} else if rem > 0 && rem <= dayMS {
			key = fmt.Sprintf("1d:%d", a.ExpiryMS)
			daysLeft = 1
		} else if rem > dayMS && rem <= 3*dayMS {
			key = fmt.Sprintf("3d:%d", a.ExpiryMS)
			daysLeft = 3
		} else {
			continue
		}
		var exists int
		_ = s.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM renewal_reminders WHERE account_id = ? AND reminder_key = ?`, a.ID, key).Scan(&exists)
		if exists == 0 {
			out = append(out, struct {
				Account     Account
				ReminderKey string
				DaysLeft    int
			}{Account: a, ReminderKey: key, DaysLeft: daysLeft})
		}
	}
	return out, rows.Err()
}

func (s *Store) MarkRenewalReminderSent(ctx context.Context, accountID int64, key string) error {
	_, err := s.db.ExecContext(ctx, `INSERT OR IGNORE INTO renewal_reminders (account_id, reminder_key) VALUES (?, ?)`, accountID, key)
	return err
}

func (s *Store) DuePaymentFollowups(ctx context.Context) ([]Order, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, telegram_id, plan_id, renewal_account_id, protocol, volume_gb, months, duration_days, limit_ip, price, price_usd, inbound_id, username, status, receipt_file_id, oxapay_track_id, created_at
		FROM orders
		WHERE status = 'awaiting_receipt' AND followup_sent = 0
		  AND created_at <= datetime('now', '-2 hours')
		  AND created_at >= datetime('now', '-3 days')
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Order
	for rows.Next() {
		var o Order
		if err := rows.Scan(&o.ID, &o.TelegramID, &o.PlanID, &o.RenewalAccountID, &o.Protocol, &o.VolumeGB, &o.Months, &o.DurationDays, &o.LimitIP, &o.Price, &o.PriceUSD, &o.InboundID, &o.Username, &o.Status, &o.ReceiptFileID, &o.OxaPayTrackID, &o.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

func (s *Store) MarkOrderFollowupSent(ctx context.Context, orderID int64) error {
	_, err := s.db.ExecContext(ctx, `UPDATE orders SET followup_sent = 1 WHERE id = ?`, orderID)
	return err
}

// --- Gateways (ZarinPal / Zibal) ---

func (s *Store) SaveGatewayConfig(ctx context.Context, cfg GatewayConfig) error {
	en := 0
	if cfg.Enabled {
		en = 1
	}
	sb := 0
	if cfg.Sandbox {
		sb = 1
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO gateway_configs (provider, merchant_id, enabled, sandbox, updated_at)
		VALUES (?, ?, ?, ?, CURRENT_TIMESTAMP)
		ON CONFLICT(provider) DO UPDATE SET
			merchant_id = CASE WHEN excluded.merchant_id != '' THEN excluded.merchant_id ELSE gateway_configs.merchant_id END,
			enabled = excluded.enabled,
			sandbox = excluded.sandbox,
			updated_at = CURRENT_TIMESTAMP
	`, cfg.Provider, strings.TrimSpace(cfg.MerchantID), en, sb)
	return err
}

func (s *Store) GetGatewayConfig(ctx context.Context, provider string) (*GatewayConfig, error) {
	var g GatewayConfig
	var en, sb int
	err := s.db.QueryRowContext(ctx, `SELECT provider, merchant_id, enabled, sandbox FROM gateway_configs WHERE provider = ?`, provider).
		Scan(&g.Provider, &g.MerchantID, &en, &sb)
	if errors.Is(err, sql.ErrNoRows) {
		return &GatewayConfig{Provider: provider}, nil
	}
	if err != nil {
		return nil, err
	}
	g.Enabled = en != 0
	g.Sandbox = sb != 0
	return &g, nil
}

func (s *Store) CreateGatewayPayment(ctx context.Context, orderID int64, provider, token, authority string, amountToman int64) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO gateway_payments (order_id, provider, token, authority, amount_toman, status)
		VALUES (?, ?, ?, ?, ?, 'pending')
	`, orderID, provider, token, authority, amountToman)
	return err
}

func (s *Store) GetGatewayPaymentByToken(ctx context.Context, token string) (*GatewayPayment, error) {
	var p GatewayPayment
	err := s.db.QueryRowContext(ctx, `
		SELECT id, order_id, provider, token, authority, amount_toman, status, ref_id, created_at
		FROM gateway_payments WHERE token = ?
	`, token).Scan(&p.ID, &p.OrderID, &p.Provider, &p.Token, &p.Authority, &p.AmountToman, &p.Status, &p.RefID, &p.CreatedAt)
	if err != nil {
		return nil, err
	}
	return &p, nil
}

func (s *Store) CompleteGatewayPayment(ctx context.Context, token, status, refID string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE gateway_payments SET status = ?, ref_id = ? WHERE token = ?`, status, refID, token)
	return err
}

// --- Support Tickets & Macros ---

func (s *Store) CreateSupportTicket(ctx context.Context, telegramID int64, subject, firstMsg string) (int64, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `INSERT INTO support_tickets (telegram_id, subject, status, priority) VALUES (?, ?, 'open', 'normal')`, telegramID, subject)
	if err != nil {
		return 0, err
	}
	tid, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO support_messages (ticket_id, sender_role, message) VALUES (?, 'user', ?)`, tid, firstMsg); err != nil {
		return 0, err
	}
	return tid, tx.Commit()
}

func (s *Store) AddSupportMessage(ctx context.Context, ticketID int64, role, message string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `INSERT INTO support_messages (ticket_id, sender_role, message) VALUES (?, ?, ?)`, ticketID, role, message); err != nil {
		return err
	}
	status := "open"
	if role == "admin" {
		status = "answered"
	}
	if _, err := tx.ExecContext(ctx, `UPDATE support_tickets SET status = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?`, status, ticketID); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) CloseSupportTicket(ctx context.Context, ticketID int64) error {
	_, err := s.db.ExecContext(ctx, `UPDATE support_tickets SET status = 'closed', updated_at = CURRENT_TIMESTAMP WHERE id = ?`, ticketID)
	return err
}

func (s *Store) ListSupportTickets(ctx context.Context) ([]SupportTicket, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, telegram_id, subject, status, priority, created_at, updated_at FROM support_tickets ORDER BY id DESC LIMIT 100`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SupportTicket
	for rows.Next() {
		var t SupportTicket
		if err := rows.Scan(&t.ID, &t.TelegramID, &t.Subject, &t.Status, &t.Priority, &t.CreatedAt, &t.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Store) GetSupportTicket(ctx context.Context, id int64) (*SupportTicket, []SupportMessage, error) {
	var t SupportTicket
	if err := s.db.QueryRowContext(ctx, `SELECT id, telegram_id, subject, status, priority, created_at, updated_at FROM support_tickets WHERE id = ?`, id).
		Scan(&t.ID, &t.TelegramID, &t.Subject, &t.Status, &t.Priority, &t.CreatedAt, &t.UpdatedAt); err != nil {
		return nil, nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, ticket_id, sender_role, message, created_at FROM support_messages WHERE ticket_id = ? ORDER BY id ASC`, id)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	var msgs []SupportMessage
	for rows.Next() {
		var m SupportMessage
		if err := rows.Scan(&m.ID, &m.TicketID, &m.SenderRole, &m.Message, &m.CreatedAt); err != nil {
			return nil, nil, err
		}
		msgs = append(msgs, m)
	}
	return &t, msgs, rows.Err()
}

func (s *Store) CreateSupportMacro(ctx context.Context, title, body string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO support_macros (title, body) VALUES (?, ?)`, title, body)
	return err
}

func (s *Store) ListSupportMacros(ctx context.Context) ([]SupportMacro, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, title, body FROM support_macros ORDER BY id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SupportMacro
	for rows.Next() {
		var m SupportMacro
		if err := rows.Scan(&m.ID, &m.Title, &m.Body); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// --- Customer Portal Tokens ---

func (s *Store) CreatePortalToken(ctx context.Context, telegramID int64) (string, error) {
	buf := make([]byte, 24)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	raw := hex.EncodeToString(buf)
	sum := sha256.Sum256([]byte(raw))
	hash := hex.EncodeToString(sum[:])
	exp := time.Now().Add(7 * 24 * time.Hour).Unix()
	if _, err := s.db.ExecContext(ctx, `INSERT INTO portal_tokens (token_hash, telegram_id, expires_at) VALUES (?, ?, ?)`, hash, telegramID, exp); err != nil {
		return "", err
	}
	return raw, nil
}

func (s *Store) ValidatePortalToken(ctx context.Context, raw string) (int64, error) {
	sum := sha256.Sum256([]byte(raw))
	hash := hex.EncodeToString(sum[:])
	var uid int64
	var exp int64
	var revoked int
	err := s.db.QueryRowContext(ctx, `SELECT telegram_id, expires_at, revoked FROM portal_tokens WHERE token_hash = ?`, hash).Scan(&uid, &exp, &revoked)
	if err != nil || revoked != 0 || time.Now().Unix() > exp {
		return 0, errors.New("لینک پورتال نامعتبر یا منقضی شده است")
	}
	return uid, nil
}

// --- Resellers ---

func (s *Store) CreateReseller(ctx context.Context, r Reseller) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO resellers (telegram_id, username, password_hash, title, wallet_balance, discount_percent, enabled)
		VALUES (?, ?, ?, ?, ?, ?, 1)
	`, r.TelegramID, strings.ToLower(strings.TrimSpace(r.Username)), r.PasswordHash, r.Title, r.WalletBalance, r.DiscountPercent)
	return err
}

func (s *Store) GetResellerByUsername(ctx context.Context, username string) (*Reseller, error) {
	var r Reseller
	var en int
	err := s.db.QueryRowContext(ctx, `
		SELECT id, telegram_id, username, password_hash, title, wallet_balance, discount_percent, enabled, created_at
		FROM resellers WHERE lower(username) = lower(?)
	`, username).Scan(&r.ID, &r.TelegramID, &r.Username, &r.PasswordHash, &r.Title, &r.WalletBalance, &r.DiscountPercent, &en, &r.CreatedAt)
	if err != nil {
		return nil, err
	}
	r.Enabled = en != 0
	return &r, nil
}

func (s *Store) ListResellers(ctx context.Context) ([]Reseller, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, telegram_id, username, password_hash, title, wallet_balance, discount_percent, enabled, created_at FROM resellers ORDER BY id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Reseller
	for rows.Next() {
		var r Reseller
		var en int
		if err := rows.Scan(&r.ID, &r.TelegramID, &r.Username, &r.PasswordHash, &r.Title, &r.WalletBalance, &r.DiscountPercent, &en, &r.CreatedAt); err != nil {
			return nil, err
		}
		r.Enabled = en != 0
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) TopupResellerWallet(ctx context.Context, id, amount int64) error {
	_, err := s.db.ExecContext(ctx, `UPDATE resellers SET wallet_balance = wallet_balance + ? WHERE id = ?`, amount, id)
	return err
}

func (s *Store) DebitResellerWallet(ctx context.Context, id, amount int64) error {
	res, err := s.db.ExecContext(ctx, `UPDATE resellers SET wallet_balance = wallet_balance - ? WHERE id = ? AND wallet_balance >= ?`, amount, id, amount)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return errors.New("موجودی کیف پول نماینده کافی نیست")
	}
	return nil
}

func (s *Store) ToggleReseller(ctx context.Context, id int64) error {
	_, err := s.db.ExecContext(ctx, `UPDATE resellers SET enabled = CASE WHEN enabled=1 THEN 0 ELSE 1 END WHERE id = ?`, id)
	return err
}

// --- Staff Admins (RBAC) ---

func (s *Store) CreateStaffAdmin(ctx context.Context, st StaffAdmin) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO staff_admins (username, password_hash, permissions, enabled)
		VALUES (?, ?, ?, 1)
	`, strings.ToLower(strings.TrimSpace(st.Username)), st.PasswordHash, st.Permissions)
	return err
}

func (s *Store) GetStaffByUsername(ctx context.Context, username string) (*StaffAdmin, error) {
	var st StaffAdmin
	var en int
	err := s.db.QueryRowContext(ctx, `
		SELECT id, username, password_hash, permissions, enabled, created_at
		FROM staff_admins WHERE lower(username) = lower(?)
	`, username).Scan(&st.ID, &st.Username, &st.PasswordHash, &st.Permissions, &en, &st.CreatedAt)
	if err != nil {
		return nil, err
	}
	st.Enabled = en != 0
	return &st, nil
}

func (s *Store) ListStaffAdmins(ctx context.Context) ([]StaffAdmin, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, username, password_hash, permissions, enabled, created_at FROM staff_admins ORDER BY id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []StaffAdmin
	for rows.Next() {
		var st StaffAdmin
		var en int
		if err := rows.Scan(&st.ID, &st.Username, &st.PasswordHash, &st.Permissions, &en, &st.CreatedAt); err != nil {
			return nil, err
		}
		st.Enabled = en != 0
		out = append(out, st)
	}
	return out, rows.Err()
}

func (s *Store) DeleteStaffAdmin(ctx context.Context, id int64) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM staff_admins WHERE id = ?`, id)
	return err
}

// --- SQLite Backup ---

func (s *Store) BackupSnapshot(ctx context.Context, destPath string) error {
	_, err := s.db.ExecContext(ctx, fmt.Sprintf(`VACUUM INTO '%s'`, strings.ReplaceAll(destPath, "'", "''")))
	return err
}
