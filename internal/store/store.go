package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/amirh55/3xui-sales-bot/internal/config"
	_ "modernc.org/sqlite"
)

type Plan struct {
	ID           int64
	Code         string
	Title        string
	Protocol     string
	VolumeGB     int
	Months       int
	DurationDays int
	LimitIP      int
	Price        int64
	PriceUSD     float64
	InboundID    int
	InboundIDs   string
	Enabled      bool
}

type Order struct {
	ID               int64
	TelegramID       int64
	PlanID           int64
	RenewalAccountID int64
	Protocol         string
	VolumeGB         int
	Months           int
	DurationDays     int
	LimitIP          int
	Price            int64
	PriceUSD         float64
	InboundID        int
	InboundIDs       string
	Username         string
	Status           string
	ReceiptFileID    string
	OxaPayTrackID    string
	CreatedAt        string
}

type Account struct {
	ID            int64
	TelegramID    int64
	OrderID       int64
	InboundID     int
	Protocol      string
	Username      string
	PanelIdentity string
	Credential    string
	SubID         string
	VolumeGB      int
	ExpiryMS      int64
	Status        string
	CreatedAt     string
}

type Stats struct {
	UsersCount    int
	ActiveAccs    int
	PaidOrders    int
	PendingOrders int
	TotalRevenue  int64
}

type Store struct {
	db *sql.DB
}

func Open(dbPath string, defaults []config.DefaultPlan) (*Store, error) {
	if dir := filepath.Dir(dbPath); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, err
		}
	}
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)

	s := &Store{db: db}
	if err := s.migrate(context.Background()); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := s.seedPlans(context.Background(), defaults); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error {
	return s.db.Close()
}

func (s *Store) migrate(ctx context.Context) error {
	stmts := []string{
		`PRAGMA foreign_keys = ON;`,
		`CREATE TABLE IF NOT EXISTS users (
			telegram_id INTEGER PRIMARY KEY,
			username TEXT NOT NULL DEFAULT '',
			full_name TEXT NOT NULL DEFAULT '',
			trial_claimed INTEGER NOT NULL DEFAULT 0,
			created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
		);`,
		`CREATE TABLE IF NOT EXISTS plans (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			code TEXT NOT NULL UNIQUE,
			title TEXT NOT NULL,
			protocol TEXT NOT NULL,
			volume_gb INTEGER NOT NULL,
			months INTEGER NOT NULL DEFAULT 0,
			duration_days INTEGER NOT NULL DEFAULT 30,
			limit_ip INTEGER NOT NULL DEFAULT 1,
			price INTEGER NOT NULL,
			price_usd REAL NOT NULL DEFAULT 0,
			inbound_id INTEGER NOT NULL,
			enabled INTEGER NOT NULL DEFAULT 1
		);`,
		`CREATE TABLE IF NOT EXISTS orders (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			telegram_id INTEGER NOT NULL,
			plan_id INTEGER NOT NULL DEFAULT 0,
			renewal_account_id INTEGER NOT NULL DEFAULT 0,
			protocol TEXT NOT NULL,
			volume_gb INTEGER NOT NULL,
			months INTEGER NOT NULL DEFAULT 0,
			duration_days INTEGER NOT NULL DEFAULT 30,
			limit_ip INTEGER NOT NULL DEFAULT 1,
			price INTEGER NOT NULL,
			price_usd REAL NOT NULL DEFAULT 0,
			inbound_id INTEGER NOT NULL,
			username TEXT NOT NULL,
			status TEXT NOT NULL DEFAULT 'awaiting_receipt',
			receipt_file_id TEXT NOT NULL DEFAULT '',
			oxapay_track_id TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
		);`,
		`CREATE TABLE IF NOT EXISTS accounts (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			telegram_id INTEGER NOT NULL,
			order_id INTEGER NOT NULL DEFAULT 0,
			inbound_id INTEGER NOT NULL,
			protocol TEXT NOT NULL,
			username TEXT NOT NULL UNIQUE,
			panel_identity TEXT NOT NULL,
			credential TEXT NOT NULL,
			sub_id TEXT NOT NULL DEFAULT '',
			volume_gb INTEGER NOT NULL,
			expiry_ms INTEGER NOT NULL,
			status TEXT NOT NULL DEFAULT 'active',
			created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
		);`,
		`CREATE TABLE IF NOT EXISTS settings (
			key TEXT PRIMARY KEY,
			value TEXT NOT NULL
		);`,
	}
	for _, stmt := range stmts {
		if _, err := s.db.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	return s.migrateFeatures(ctx)
}

func (s *Store) seedPlans(ctx context.Context, defaults []config.DefaultPlan) error {
	for _, p := range defaults {
		if p.Code == "" || p.Protocol == "" || p.Inbound <= 0 {
			continue
		}
		title := p.Title
		if title == "" {
			title = p.Code
		}
		days := p.DurationDays
		if days <= 0 && p.Months > 0 {
			days = p.Months * 30
		}
		if days <= 0 {
			days = 30
		}
		limitIP := p.LimitIP
		if limitIP <= 0 {
			limitIP = 1
		}
		_, err := s.db.ExecContext(ctx, `
			INSERT INTO plans (code, title, protocol, volume_gb, months, duration_days, limit_ip, price, price_usd, inbound_id, enabled)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1)
			ON CONFLICT(code) DO NOTHING
		`, p.Code, title, strings.ToLower(p.Protocol), p.VolumeGB, p.Months, days, limitIP, p.Price, p.PriceUSD, p.Inbound)
		if err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) UpsertUserWithRef(ctx context.Context, telegramID int64, username, fullName string, referrerID int64) error {
	if referrerID == telegramID || referrerID < 0 {
		referrerID = 0
	}
	// Only set referred_by on initial INSERT (first /start ever). Existing users never get a referrer.
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO users (telegram_id, username, full_name, referred_by)
		VALUES (?, ?, ?, ?)
		ON CONFLICT(telegram_id) DO UPDATE SET
			username = excluded.username,
			full_name = excluded.full_name
	`, telegramID, username, fullName, referrerID)
	return err
}

func (s *Store) UpsertUser(ctx context.Context, telegramID int64, username, fullName string) error {
	return s.UpsertUserWithRef(ctx, telegramID, username, fullName, 0)
}

func (s *Store) HasClaimedTrial(ctx context.Context, telegramID int64) (bool, error) {
	var claimed int
	err := s.db.QueryRowContext(ctx, `SELECT trial_claimed FROM users WHERE telegram_id = ?`, telegramID).Scan(&claimed)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return claimed != 0, err
}

func (s *Store) MarkTrialClaimed(ctx context.Context, telegramID int64) error {
	_, err := s.db.ExecContext(ctx, `UPDATE users SET trial_claimed = 1 WHERE telegram_id = ?`, telegramID)
	return err
}

func (s *Store) ListPlans(ctx context.Context, onlyEnabled bool) ([]Plan, error) {
	q := `SELECT id, code, title, protocol, volume_gb, months, duration_days, limit_ip, price, price_usd, inbound_id, inbound_ids, enabled FROM plans`
	if onlyEnabled {
		q += ` WHERE enabled = 1`
	}
	q += ` ORDER BY id ASC`
	rows, err := s.db.QueryContext(ctx, q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Plan
	for rows.Next() {
		var p Plan
		var enabled int
		if err := rows.Scan(&p.ID, &p.Code, &p.Title, &p.Protocol, &p.VolumeGB, &p.Months, &p.DurationDays, &p.LimitIP, &p.Price, &p.PriceUSD, &p.InboundID, &p.InboundIDs, &enabled); err != nil {
			return nil, err
		}
		if p.InboundIDs == "" && p.InboundID > 0 {
			p.InboundIDs = fmt.Sprintf("%d", p.InboundID)
		}
		p.Enabled = enabled != 0
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) GetPlan(ctx context.Context, id int64) (*Plan, error) {
	var p Plan
	var enabled int
	err := s.db.QueryRowContext(ctx, `
		SELECT id, code, title, protocol, volume_gb, months, duration_days, limit_ip, price, price_usd, inbound_id, inbound_ids, enabled
		FROM plans WHERE id = ?
	`, id).Scan(&p.ID, &p.Code, &p.Title, &p.Protocol, &p.VolumeGB, &p.Months, &p.DurationDays, &p.LimitIP, &p.Price, &p.PriceUSD, &p.InboundID, &p.InboundIDs, &enabled)
	if err != nil {
		return nil, err
	}
	if p.InboundIDs == "" && p.InboundID > 0 {
		p.InboundIDs = fmt.Sprintf("%d", p.InboundID)
	}
	p.Enabled = enabled != 0
	return &p, nil
}

func (s *Store) CreatePlan(ctx context.Context, p Plan) (int64, error) {
	days := p.DurationDays
	if days <= 0 && p.Months > 0 {
		days = p.Months * 30
	}
	if days <= 0 {
		days = 30
	}
	limitIP := p.LimitIP
	if limitIP <= 0 {
		limitIP = 1
	}
	inbIDs := strings.TrimSpace(p.InboundIDs)
	if inbIDs == "" && p.InboundID > 0 {
		inbIDs = fmt.Sprintf("%d", p.InboundID)
	}
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO plans (code, title, protocol, volume_gb, months, duration_days, limit_ip, price, price_usd, inbound_id, inbound_ids, enabled)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1)
	`, p.Code, p.Title, strings.ToLower(p.Protocol), p.VolumeGB, p.Months, days, limitIP, p.Price, p.PriceUSD, p.InboundID, inbIDs)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func (s *Store) DeletePlan(ctx context.Context, id int64) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM plans WHERE id = ?`, id)
	return err
}

func (s *Store) UpdatePlan(ctx context.Context, p Plan) error {
	days := p.DurationDays
	if days <= 0 && p.Months > 0 {
		days = p.Months * 30
	}
	if days <= 0 {
		days = 30
	}
	limitIP := p.LimitIP
	if limitIP <= 0 {
		limitIP = 1
	}
	inbIDs := strings.TrimSpace(p.InboundIDs)
	if inbIDs == "" && p.InboundID > 0 {
		inbIDs = fmt.Sprintf("%d", p.InboundID)
	}
	_, err := s.db.ExecContext(ctx, `
		UPDATE plans
		SET code = ?, title = ?, protocol = ?, volume_gb = ?, duration_days = ?, limit_ip = ?, price = ?, price_usd = ?, inbound_id = ?, inbound_ids = ?
		WHERE id = ?
	`, p.Code, p.Title, strings.ToLower(p.Protocol), p.VolumeGB, days, limitIP, p.Price, p.PriceUSD, p.InboundID, inbIDs, p.ID)
	return err
}

func (s *Store) UsernameExistsInDB(ctx context.Context, username string) (bool, error) {
	var cnt int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM accounts WHERE lower(username) = lower(?)`, username).Scan(&cnt)
	if err != nil {
		return false, err
	}
	if cnt > 0 {
		return true, nil
	}
	err = s.db.QueryRowContext(ctx, `
		SELECT COUNT(1) FROM orders
		WHERE lower(username) = lower(?) AND status IN ('awaiting_receipt', 'review', 'paid')
	`, username).Scan(&cnt)
	return cnt > 0, err
}

func (s *Store) CreateOrder(ctx context.Context, telegramID int64, p *Plan, username string) (int64, error) {
	days := p.DurationDays
	if days <= 0 {
		days = p.Months * 30
	}
	inbIDs := strings.TrimSpace(p.InboundIDs)
	if inbIDs == "" && p.InboundID > 0 {
		inbIDs = fmt.Sprintf("%d", p.InboundID)
	}
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO orders (telegram_id, plan_id, renewal_account_id, protocol, volume_gb, months, duration_days, limit_ip, price, price_usd, inbound_id, inbound_ids, username, status)
		VALUES (?, ?, 0, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'awaiting_receipt')
	`, telegramID, p.ID, p.Protocol, p.VolumeGB, p.Months, days, p.LimitIP, p.Price, p.PriceUSD, p.InboundID, inbIDs, username)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func (s *Store) CreateRenewalOrder(ctx context.Context, telegramID int64, acc *Account, p *Plan) (int64, error) {
	days := p.DurationDays
	if days <= 0 {
		days = p.Months * 30
	}
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO orders (telegram_id, plan_id, renewal_account_id, protocol, volume_gb, months, duration_days, limit_ip, price, price_usd, inbound_id, username, status)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'awaiting_receipt')
	`, telegramID, p.ID, acc.ID, acc.Protocol, p.VolumeGB, p.Months, days, p.LimitIP, p.Price, p.PriceUSD, acc.InboundID, acc.Username)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func (s *Store) SetOxaPayTrackID(ctx context.Context, orderID int64, trackID string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE orders SET oxapay_track_id = ? WHERE id = ?`, trackID, orderID)
	return err
}

func (s *Store) AttachReceipt(ctx context.Context, orderID int64, telegramID int64, fileID string) error {
	res, err := s.db.ExecContext(ctx, `
		UPDATE orders SET receipt_file_id = ?, status = 'review'
		WHERE id = ? AND telegram_id = ? AND status = 'awaiting_receipt'
	`, fileID, orderID, telegramID)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return errors.New("سفارش در وضعیت انتظار رسید یافت نشد")
	}
	return nil
}

func (s *Store) GetOrder(ctx context.Context, id int64) (*Order, error) {
	var o Order
	err := s.db.QueryRowContext(ctx, `
		SELECT id, telegram_id, plan_id, renewal_account_id, protocol, volume_gb, months, duration_days, limit_ip, price, price_usd, inbound_id, inbound_ids, username, status, receipt_file_id, oxapay_track_id, created_at
		FROM orders WHERE id = ?
	`, id).Scan(&o.ID, &o.TelegramID, &o.PlanID, &o.RenewalAccountID, &o.Protocol, &o.VolumeGB, &o.Months, &o.DurationDays, &o.LimitIP, &o.Price, &o.PriceUSD, &o.InboundID, &o.InboundIDs, &o.Username, &o.Status, &o.ReceiptFileID, &o.OxaPayTrackID, &o.CreatedAt)
	if err != nil {
		return nil, err
	}
	if o.InboundIDs == "" && o.InboundID > 0 {
		o.InboundIDs = fmt.Sprintf("%d", o.InboundID)
	}
	return &o, nil
}

func (s *Store) ListPendingOrders(ctx context.Context) ([]Order, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, telegram_id, plan_id, renewal_account_id, protocol, volume_gb, months, duration_days, limit_ip, price, price_usd, inbound_id, inbound_ids, username, status, receipt_file_id, oxapay_track_id, created_at
		FROM orders WHERE status = 'review' ORDER BY id ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Order
	for rows.Next() {
		var o Order
		if err := rows.Scan(&o.ID, &o.TelegramID, &o.PlanID, &o.RenewalAccountID, &o.Protocol, &o.VolumeGB, &o.Months, &o.DurationDays, &o.LimitIP, &o.Price, &o.PriceUSD, &o.InboundID, &o.InboundIDs, &o.Username, &o.Status, &o.ReceiptFileID, &o.OxaPayTrackID, &o.CreatedAt); err != nil {
			return nil, err
		}
		if o.InboundIDs == "" && o.InboundID > 0 {
			o.InboundIDs = fmt.Sprintf("%d", o.InboundID)
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

func (s *Store) SetOrderStatus(ctx context.Context, orderID int64, status string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE orders SET status = ? WHERE id = ?`, status, orderID)
	return err
}

func (s *Store) CreateAccount(ctx context.Context, a Account) (int64, error) {
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO accounts (telegram_id, order_id, inbound_id, protocol, username, panel_identity, credential, sub_id, volume_gb, expiry_ms, status)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'active')
	`, a.TelegramID, a.OrderID, a.InboundID, a.Protocol, a.Username, a.PanelIdentity, a.Credential, a.SubID, a.VolumeGB, a.ExpiryMS)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func (s *Store) ListUserAccounts(ctx context.Context, telegramID int64) ([]Account, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, telegram_id, order_id, inbound_id, protocol, username, panel_identity, credential, sub_id, volume_gb, expiry_ms, status, created_at
		FROM accounts WHERE telegram_id = ? ORDER BY id DESC
	`, telegramID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Account
	for rows.Next() {
		var a Account
		if err := rows.Scan(&a.ID, &a.TelegramID, &a.OrderID, &a.InboundID, &a.Protocol, &a.Username, &a.PanelIdentity, &a.Credential, &a.SubID, &a.VolumeGB, &a.ExpiryMS, &a.Status, &a.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *Store) GetAccount(ctx context.Context, id int64) (*Account, error) {
	var a Account
	err := s.db.QueryRowContext(ctx, `
		SELECT id, telegram_id, order_id, inbound_id, protocol, username, panel_identity, credential, sub_id, volume_gb, expiry_ms, status, created_at
		FROM accounts WHERE id = ?
	`, id).Scan(&a.ID, &a.TelegramID, &a.OrderID, &a.InboundID, &a.Protocol, &a.Username, &a.PanelIdentity, &a.Credential, &a.SubID, &a.VolumeGB, &a.ExpiryMS, &a.Status, &a.CreatedAt)
	if err != nil {
		return nil, err
	}
	return &a, nil
}

func (s *Store) UpdateAccountExpiryAndVolume(ctx context.Context, id int64, expiryMS int64, volumeGB int) error {
	_, err := s.db.ExecContext(ctx, `UPDATE accounts SET expiry_ms = ?, volume_gb = ?, status = 'active' WHERE id = ?`, expiryMS, volumeGB, id)
	return err
}

func (s *Store) GetSetting(ctx context.Context, key string) (string, error) {
	var val string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = ?`, key).Scan(&val)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return val, err
}

func (s *Store) SetSetting(ctx context.Context, key, val string) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO settings (key, value) VALUES (?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value
	`, key, val)
	return err
}

func (s *Store) GetAllSettings(ctx context.Context) (map[string]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT key, value FROM settings`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]string)
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		out[k] = v
	}
	return out, rows.Err()
}

func (s *Store) SetSettingsBulk(ctx context.Context, kv map[string]string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for k, v := range kv {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO settings (key, value) VALUES (?, ?)
			ON CONFLICT(key) DO UPDATE SET value = excluded.value
		`, k, v); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) GetStats(ctx context.Context) (Stats, error) {
	var st Stats
	_ = s.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM users`).Scan(&st.UsersCount)
	_ = s.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM accounts WHERE status = 'active'`).Scan(&st.ActiveAccs)
	_ = s.db.QueryRowContext(ctx, `SELECT COUNT(1), COALESCE(SUM(price), 0) FROM orders WHERE status = 'paid'`).Scan(&st.PaidOrders, &st.TotalRevenue)
	_ = s.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM orders WHERE status = 'review'`).Scan(&st.PendingOrders)
	return st, nil
}

func (s *Store) AllUserIDs(ctx context.Context) ([]int64, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT telegram_id FROM users`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

type User struct {
	TelegramID   int64
	Username     string
	FullName     string
	TrialClaimed bool
	CreatedAt    string
}

func (s *Store) ListUsers(ctx context.Context, limit int) ([]User, error) {
	if limit <= 0 {
		limit = 200
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT telegram_id, username, full_name, trial_claimed, created_at
		FROM users ORDER BY created_at DESC LIMIT ?
	`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []User
	for rows.Next() {
		var u User
		var claimed int
		if err := rows.Scan(&u.TelegramID, &u.Username, &u.FullName, &claimed, &u.CreatedAt); err != nil {
			return nil, err
		}
		u.TrialClaimed = claimed != 0
		out = append(out, u)
	}
	return out, rows.Err()
}

func (s *Store) ListAllOrders(ctx context.Context, limit int) ([]Order, error) {
	if limit <= 0 {
		limit = 200
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, telegram_id, plan_id, renewal_account_id, protocol, volume_gb, months, duration_days, limit_ip, price, price_usd, inbound_id, inbound_ids, username, status, receipt_file_id, oxapay_track_id, created_at
		FROM orders ORDER BY id DESC LIMIT ?
	`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Order
	for rows.Next() {
		var o Order
		if err := rows.Scan(&o.ID, &o.TelegramID, &o.PlanID, &o.RenewalAccountID, &o.Protocol, &o.VolumeGB, &o.Months, &o.DurationDays, &o.LimitIP, &o.Price, &o.PriceUSD, &o.InboundID, &o.InboundIDs, &o.Username, &o.Status, &o.ReceiptFileID, &o.OxaPayTrackID, &o.CreatedAt); err != nil {
			return nil, err
		}
		if o.InboundIDs == "" && o.InboundID > 0 {
			o.InboundIDs = fmt.Sprintf("%d", o.InboundID)
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

func (s *Store) ListAllAccounts(ctx context.Context, limit int) ([]Account, error) {
	if limit <= 0 {
		limit = 200
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, telegram_id, order_id, inbound_id, protocol, username, panel_identity, credential, sub_id, volume_gb, expiry_ms, status, created_at
		FROM accounts ORDER BY id DESC LIMIT ?
	`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Account
	for rows.Next() {
		var a Account
		if err := rows.Scan(&a.ID, &a.TelegramID, &a.OrderID, &a.InboundID, &a.Protocol, &a.Username, &a.PanelIdentity, &a.Credential, &a.SubID, &a.VolumeGB, &a.ExpiryMS, &a.Status, &a.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *Store) TogglePlan(ctx context.Context, id int64) error {
	_, err := s.db.ExecContext(ctx, `UPDATE plans SET enabled = CASE WHEN enabled = 1 THEN 0 ELSE 1 END WHERE id = ?`, id)
	return err
}

func (s *Store) DeleteAccount(ctx context.Context, id int64) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM accounts WHERE id = ?`, id)
	return err
}
