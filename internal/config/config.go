package config

import (
	"encoding/json"
	"errors"
	"os"
	"strconv"
	"strings"

	"github.com/joho/godotenv"
)

type DefaultPlan struct {
	Code         string  `json:"code"`
	Title        string  `json:"title"`
	Protocol     string  `json:"protocol"`
	VolumeGB     int     `json:"volume_gb"`
	Months       int     `json:"months"`
	DurationDays int     `json:"duration_days"`
	LimitIP      int     `json:"limit_ip"`
	Price        int64   `json:"price"`
	PriceUSD     float64 `json:"price_usd"`
	Inbound      int     `json:"inbound_id"`
}

type Config struct {
	BotToken            string
	AdminIDs            map[int64]bool
	XUIBaseURL          string
	XUIUsername         string
	XUIPassword         string
	XUIAPIToken         string
	XUIVerifyTLS        bool
	XUISubURL           string
	PublicHost          string
	DatabasePath        string
	CardNumber          string
	CardholderName      string
	CardBankName        string
	PaymentInstructions string
	OxaPayAPIKey        string
	OxaPaySandbox       bool
	OxaPayFeeByPayer    bool
	DollarRateToman     int64
	WebListenAddr       string
	WebPublicURL        string
	BotUsername         string
	BackupDir           string
	WebAdminUser        string
	WebAdminPassword    string
	WebCookieSecure     bool
	DefaultPlans        []DefaultPlan
}

func Load() (*Config, error) {
	_ = godotenv.Load()

	token := strings.TrimSpace(os.Getenv("BOT_TOKEN"))
	if token == "" {
		return nil, errors.New("BOT_TOKEN تنظیم نشده است")
	}

	adminIDs := make(map[int64]bool)
	for _, part := range strings.Split(os.Getenv("ADMIN_IDS"), ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		id, err := strconv.ParseInt(part, 10, 64)
		if err != nil || id <= 0 {
			return nil, errors.New("ADMIN_IDS نامعتبر است")
		}
		adminIDs[id] = true
	}
	if len(adminIDs) == 0 {
		return nil, errors.New("حداقل یک ADMIN_IDS لازم است")
	}

	baseURL := strings.TrimRight(strings.TrimSpace(firstNonEmpty(os.Getenv("XUI_BASE_URL"), os.Getenv("VPNUI_BASE_URL"))), "/")
	username := strings.TrimSpace(firstNonEmpty(os.Getenv("XUI_USERNAME"), os.Getenv("VPNUI_USERNAME")))
	password := firstNonEmpty(os.Getenv("XUI_PASSWORD"), os.Getenv("VPNUI_PASSWORD"))
	apiToken := strings.TrimSpace(os.Getenv("XUI_API_TOKEN"))
	if baseURL == "" || (apiToken == "" && (username == "" || password == "")) {
		return nil, errors.New("XUI_BASE_URL و (XUI_API_TOKEN یا XUI_USERNAME/XUI_PASSWORD) لازم است")
	}

	verifyTLS := parseBool(firstNonEmpty(os.Getenv("XUI_VERIFY_TLS"), os.Getenv("VPNUI_VERIFY_TLS")), true)

	var plans []DefaultPlan
	if raw := strings.TrimSpace(os.Getenv("DEFAULT_PLANS_JSON")); raw != "" {
		if err := json.Unmarshal([]byte(raw), &plans); err != nil {
			return nil, errors.New("DEFAULT_PLANS_JSON نامعتبر است")
		}
	}

	dbPath := strings.TrimSpace(os.Getenv("DATABASE_PATH"))
	if dbPath == "" {
		dbPath = "./data/bot.sqlite3"
	}

	webAddr := strings.TrimSpace(os.Getenv("WEB_LISTEN_ADDR"))
	if webAddr == "" {
		webAddr = ":8080"
	}

	payInstr := strings.TrimSpace(os.Getenv("PAYMENT_INSTRUCTIONS"))
	if payInstr == "" {
		payInstr = "مبلغ را به شماره کارت زیر واریز کرده و تصویر رسید را ارسال کنید."
	}

	dollarRate, _ := strconv.ParseInt(strings.TrimSpace(os.Getenv("DOLLAR_RATE_TOMAN")), 10, 64)

	webUser := strings.TrimSpace(os.Getenv("WEB_ADMIN_USER"))
	if webUser == "" {
		webUser = "admin"
	}
	webPass := strings.TrimSpace(os.Getenv("WEB_ADMIN_PASSWORD"))

	webPublicURL := strings.TrimRight(strings.TrimSpace(os.Getenv("WEB_PUBLIC_URL")), "/")
	botUsername := strings.TrimPrefix(strings.TrimSpace(os.Getenv("TELEGRAM_BOT_USERNAME")), "@")
	backupDir := strings.TrimSpace(os.Getenv("BACKUP_DIR"))
	if backupDir == "" {
		backupDir = "./data/backups"
	}

	return &Config{
		BotToken:            token,
		AdminIDs:            adminIDs,
		XUIBaseURL:          baseURL,
		XUIUsername:         username,
		XUIPassword:         password,
		XUIAPIToken:         apiToken,
		XUIVerifyTLS:        verifyTLS,
		XUISubURL:           strings.TrimRight(strings.TrimSpace(os.Getenv("XUI_SUB_URL")), "/"),
		PublicHost:          strings.TrimSpace(os.Getenv("VPN_PUBLIC_HOST")),
		DatabasePath:        dbPath,
		CardNumber:          strings.TrimSpace(os.Getenv("CARD_NUMBER")),
		CardholderName:      strings.TrimSpace(os.Getenv("CARDHOLDER_NAME")),
		CardBankName:        strings.TrimSpace(os.Getenv("CARD_BANK_NAME")),
		PaymentInstructions: payInstr,
		OxaPayAPIKey:        strings.TrimSpace(os.Getenv("OXAPAY_MERCHANT_API_KEY")),
		OxaPaySandbox:       parseBool(os.Getenv("OXAPAY_SANDBOX"), false),
		OxaPayFeeByPayer:    parseBool(os.Getenv("OXAPAY_FEE_BY_PAYER"), true),
		DollarRateToman:     dollarRate,
		WebListenAddr:       webAddr,
		WebPublicURL:        webPublicURL,
		BotUsername:         botUsername,
		BackupDir:           backupDir,
		WebAdminUser:        webUser,
		WebAdminPassword:    webPass,
		WebCookieSecure:     parseBool(os.Getenv("WEB_COOKIE_SECURE"), true),
		DefaultPlans:        plans,
	}, nil
}

func firstNonEmpty(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}

func parseBool(v string, def bool) bool {
	v = strings.ToLower(strings.TrimSpace(v))
	if v == "" {
		return def
	}
	return v != "0" && v != "false" && v != "no" && v != "off"
}
