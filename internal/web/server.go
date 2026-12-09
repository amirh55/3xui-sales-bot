package web

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/amirh55/3xui-sales-bot/internal/config"
	"github.com/amirh55/3xui-sales-bot/internal/security"
	"github.com/amirh55/3xui-sales-bot/internal/service"
	"github.com/amirh55/3xui-sales-bot/internal/store"
	"github.com/amirh55/3xui-sales-bot/internal/xui"
)

type Notifier interface {
	NotifyUser(chatID int64, text string)
	NotifyProvisioned(chatID int64, res *service.ProvisionedResult)
}

type Server struct {
	cfg      *config.Config
	store    *store.Store
	panel    *xui.Client
	notifier Notifier
	secret   []byte
	tpl      *template.Template
}

func NewServer(cfg *config.Config, st *store.Store, panel *xui.Client, notifier Notifier) *Server {
	sec := make([]byte, 32)
	_, _ = rand.Read(sec)
	if cfg.WebAdminPassword == "" {
		buf := make([]byte, 12)
		_, _ = rand.Read(buf)
		cfg.WebAdminPassword = hex.EncodeToString(buf)
	}

	funcMap := template.FuncMap{
		"upper": strings.ToUpper,
		"fmtTime": func(ms int64) string {
			if ms <= 0 {
				return "بدون انقضا"
			}
			return time.UnixMilli(ms).Format("2006-01-02 15:04")
		},
		"fmtVol": func(gb int) string {
			if gb <= 0 {
				return "نامحدود"
			}
			return fmt.Sprintf("%d GB", gb)
		},
	}

	tpl := template.Must(template.New("base").Funcs(funcMap).Parse(templatesHTML))
	return &Server{
		cfg:      cfg,
		store:    st,
		panel:    panel,
		notifier: notifier,
		secret:   sec,
		tpl:      tpl,
	}
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", s.handleHealth)
	mux.HandleFunc("/login", s.handleLogin)
	mux.HandleFunc("/logout", s.requireAuth(s.handleLogout))
	mux.HandleFunc("/payments/callback/", s.handleGatewayCallback)
	mux.HandleFunc("/portal/", s.handleCustomerPortal)
	mux.HandleFunc("/reseller/login", s.handleResellerLogin)
	mux.HandleFunc("/reseller", s.handleResellerPortal)

	mux.HandleFunc("/", s.requireAuth(s.handleDashboard))
	mux.HandleFunc("/orders", s.requirePerm("orders", s.handleOrders))
	mux.HandleFunc("/orders/approve", s.requirePerm("orders", s.handleOrderApprove))
	mux.HandleFunc("/orders/reject", s.requirePerm("orders", s.handleOrderReject))
	mux.HandleFunc("/orders/receipt", s.requirePerm("orders", s.handleOrderReceipt))
	mux.HandleFunc("/reports/export.csv", s.requirePerm("orders", s.handleReportCSV))
	mux.HandleFunc("/accounts", s.requirePerm("accounts", s.handleAccounts))
	mux.HandleFunc("/accounts/delete", s.requirePerm("accounts", s.handleAccountDelete))
	mux.HandleFunc("/plans", s.requirePerm("plans", s.handlePlans))
	mux.HandleFunc("/plans/create", s.requirePerm("plans", s.handlePlanCreate))
	mux.HandleFunc("/plans/edit", s.requirePerm("plans", s.handlePlanEdit))
	mux.HandleFunc("/plans/toggle", s.requirePerm("plans", s.handlePlanToggle))
	mux.HandleFunc("/plans/delete", s.requirePerm("plans", s.handlePlanDelete))
	mux.HandleFunc("/dynamic/create", s.requirePerm("plans", s.handleDynamicCreate))
	mux.HandleFunc("/dynamic/delete", s.requirePerm("plans", s.handleDynamicDelete))
	mux.HandleFunc("/discounts", s.requirePerm("plans", s.handleDiscounts))
	mux.HandleFunc("/discounts/create", s.requirePerm("plans", s.handleDiscountCreate))
	mux.HandleFunc("/discounts/toggle", s.requirePerm("plans", s.handleDiscountToggle))
	mux.HandleFunc("/discounts/delete", s.requirePerm("plans", s.handleDiscountDelete))
	mux.HandleFunc("/resellers", s.requirePerm("resellers", s.handleResellersAdmin))
	mux.HandleFunc("/resellers/create", s.requirePerm("resellers", s.handleResellerCreate))
	mux.HandleFunc("/resellers/topup", s.requirePerm("resellers", s.handleResellerTopup))
	mux.HandleFunc("/resellers/toggle", s.requirePerm("resellers", s.handleResellerToggle))
	mux.HandleFunc("/support", s.requirePerm("support", s.handleSupport))
	mux.HandleFunc("/support/reply", s.requirePerm("support", s.handleSupportReply))
	mux.HandleFunc("/support/close", s.requirePerm("support", s.handleSupportClose))
	mux.HandleFunc("/support/macro", s.requirePerm("support", s.handleMacroCreate))
	mux.HandleFunc("/messaging", s.requirePerm("support", s.handleMessaging))
	mux.HandleFunc("/messaging/direct", s.requirePerm("support", s.handleMessagingDirect))
	mux.HandleFunc("/messaging/broadcast", s.requirePerm("support", s.handleMessagingBroadcast))
	mux.HandleFunc("/users", s.requirePerm("users", s.handleUsers))
	mux.HandleFunc("/staff", s.requirePerm("staff", s.handleStaff))
	mux.HandleFunc("/staff/create", s.requirePerm("staff", s.handleStaffCreate))
	mux.HandleFunc("/staff/delete", s.requirePerm("staff", s.handleStaffDelete))
	mux.HandleFunc("/backups/download", s.requirePerm("backups", s.handleBackupDownload))
	mux.HandleFunc("/settings", s.requirePerm("settings", s.handleSettings))
	return mux
}

func (s *Server) sign(val string) string {
	mac := hmac.New(sha256.New, s.secret)
	mac.Write([]byte(val))
	return val + "." + hex.EncodeToString(mac.Sum(nil))
}

func (s *Server) verify(signed string) (string, bool) {
	idx := strings.LastIndex(signed, ".")
	if idx <= 0 {
		return "", false
	}
	val := signed[:idx]
	expected := s.sign(val)
	if subtle.ConstantTimeCompare([]byte(signed), []byte(expected)) != 1 {
		return "", false
	}
	return val, true
}

func (s *Server) csrfToken(sessionVal string) string {
	mac := hmac.New(sha256.New, s.secret)
	mac.Write([]byte("csrf:" + sessionVal))
	return hex.EncodeToString(mac.Sum(nil))
}

func (s *Server) isAuthenticated(r *http.Request) (string, bool) {
	c, err := r.Cookie("xui_shop_session")
	if err != nil {
		return "", false
	}
	val, ok := s.verify(c.Value)
	if !ok {
		return "", false
	}
	parts := strings.SplitN(val, "|", 2)
	if len(parts) != 2 {
		return "", false
	}
	exp, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil || time.Now().Unix() > exp {
		return "", false
	}
	return val, true
}

func (s *Server) requireAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		sess, ok := s.isAuthenticated(r)
		if !ok {
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return
		}
		if r.Method == http.MethodPost {
			if err := r.ParseForm(); err != nil {
				http.Error(w, "Bad Request", http.StatusBadRequest)
				return
			}
			got := r.FormValue("csrf")
			want := s.csrfToken(sess)
			if subtle.ConstantTimeCompare([]byte(got), []byte(want)) != 1 {
				http.Error(w, "Invalid CSRF token", http.StatusForbidden)
				return
			}
		}
		next(w, r)
	}
}

func (s *Server) requirePerm(perm string, next http.HandlerFunc) http.HandlerFunc {
	return s.requireAuth(func(w http.ResponseWriter, r *http.Request) {
		sess, _ := s.isAuthenticated(r)
		parts := strings.SplitN(sess, "|", 2)
		username := parts[0]
		if username == s.cfg.WebAdminUser {
			next(w, r)
			return
		}
		st, err := s.store.GetStaffByUsername(r.Context(), username)
		if err != nil || !st.Enabled {
			http.Error(w, "Forbidden", http.StatusForbidden)
			return
		}
		for _, p := range strings.Split(st.Permissions, ",") {
			if strings.TrimSpace(p) == perm || strings.TrimSpace(p) == "*" {
				next(w, r)
				return
			}
		}
		http.Error(w, "شما دسترسی به این بخش را ندارید.", http.StatusForbidden)
	})
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	stats, _ := s.store.GetStats(r.Context())
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"status": "ok",
		"stats":  stats,
	})
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.isAuthenticated(r); ok && r.Method == http.MethodGet {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	data := map[string]any{"Error": ""}
	if r.Method == http.MethodPost {
		_ = r.ParseForm()
		user := strings.TrimSpace(r.FormValue("username"))
		pass := r.FormValue("password")
		uOK := subtle.ConstantTimeCompare([]byte(user), []byte(s.cfg.WebAdminUser)) == 1
		pOK := subtle.ConstantTimeCompare([]byte(pass), []byte(s.cfg.WebAdminPassword)) == 1
		staffOK := false
		if !(uOK && pOK) {
			if st, err := s.store.GetStaffByUsername(r.Context(), user); err == nil && st.Enabled {
				staffOK = security.VerifyPassword(pass, st.PasswordHash)
			}
		}
		if (uOK && pOK) || staffOK {
			exp := time.Now().Add(24 * time.Hour).Unix()
			val := fmt.Sprintf("%s|%d", user, exp)
			http.SetCookie(w, &http.Cookie{
				Name:     "xui_shop_session",
				Value:    s.sign(val),
				Path:     "/",
				HttpOnly: true,
				Secure:   s.cfg.WebCookieSecure,
				SameSite: http.SameSiteLaxMode,
				MaxAge:   86400,
			})
			http.Redirect(w, r, "/", http.StatusSeeOther)
			return
		}
		data["Error"] = "نام کاربری یا رمز عبور اشتباه است."
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = s.tpl.ExecuteTemplate(w, "login", data)
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     "xui_shop_session",
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		MaxAge:   -1,
	})
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

func (s *Server) renderPage(w http.ResponseWriter, r *http.Request, name string, data map[string]any) {
	sess, _ := s.isAuthenticated(r)
	data["CSRF"] = s.csrfToken(sess)
	data["Active"] = name
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = s.tpl.ExecuteTemplate(w, name, data)
}

func (s *Server) fetchLiveInbounds(ctx context.Context) ([]xui.Inbound, string) {
	if s.panel == nil {
		return nil, ""
	}
	qctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	list, err := s.panel.ListInbounds(qctx)
	if err != nil {
		return nil, err.Error()
	}
	return list, ""
}

func (s *Server) effectiveConfig(ctx context.Context) *config.Config {
	copyCfg := *s.cfg
	m, err := s.store.GetAllSettings(ctx)
	if err != nil {
		return &copyCfg
	}
	if v := strings.TrimSpace(m["card_number"]); v != "" {
		copyCfg.CardNumber = v
	}
	if v := strings.TrimSpace(m["cardholder_name"]); v != "" {
		copyCfg.CardholderName = v
	}
	if v := strings.TrimSpace(m["card_bank_name"]); v != "" {
		copyCfg.CardBankName = v
	}
	if v := strings.TrimSpace(m["payment_instructions"]); v != "" {
		copyCfg.PaymentInstructions = v
	}
	if v := strings.TrimSpace(m["vpn_public_host"]); v != "" {
		copyCfg.PublicHost = v
	}
	if v := strings.TrimSpace(m["xui_sub_url"]); v != "" {
		copyCfg.XUISubURL = strings.TrimRight(v, "/")
	}
	if v, ok := m["dollar_rate_toman"]; ok && strings.TrimSpace(v) != "" {
		if rate, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64); err == nil {
			copyCfg.DollarRateToman = rate
		}
	}
	if v := strings.TrimSpace(m["oxapay_merchant_api_key"]); v != "" {
		copyCfg.OxaPayAPIKey = v
	}
	if v, ok := m["oxapay_sandbox"]; ok && v != "" {
		copyCfg.OxaPaySandbox = v == "true" || v == "1"
	}
	if v, ok := m["oxapay_fee_by_payer"]; ok && v != "" {
		copyCfg.OxaPayFeeByPayer = v == "true" || v == "1"
	}
	return &copyCfg
}

func (s *Server) handleDashboard(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	stats, _ := s.store.GetStats(r.Context())
	inbounds, panelErr := s.fetchLiveInbounds(r.Context())
	s.renderPage(w, r, "dashboard", map[string]any{
		"Stats":    stats,
		"Inbounds": inbounds,
		"PanelErr": panelErr,
	})
}

func (s *Server) handleOrders(w http.ResponseWriter, r *http.Request) {
	orders, _ := s.store.ListAllOrders(r.Context(), 200)
	s.renderPage(w, r, "orders", map[string]any{
		"Orders": orders,
		"Flash":  r.URL.Query().Get("msg"),
	})
}

func (s *Server) handleOrderApprove(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Redirect(w, r, "/orders", http.StatusSeeOther)
		return
	}
	oid, _ := strconv.ParseInt(r.FormValue("id"), 10, 64)
	o, err := s.store.GetOrder(r.Context(), oid)
	if err != nil || (o.Status != "review" && o.Status != "awaiting_receipt" && o.Status != "failed") {
		http.Redirect(w, r, "/orders?msg="+url.QueryEscape("سفارش قابل تأیید نیست"), http.StatusSeeOther)
		return
	}

	days := o.DurationDays
	if days <= 0 {
		days = o.Months * 30
	}
	if o.RenewalAccountID > 0 {
		acc, err := s.store.GetAccount(r.Context(), o.RenewalAccountID)
		if err != nil {
			http.Redirect(w, r, "/orders?msg="+url.QueryEscape("اکانت مبدا یافت نشد"), http.StatusSeeOther)
			return
		}
		newExp, err := service.RenewPanelAccount(r.Context(), s.panel, acc.InboundID, acc.Protocol, acc.PanelIdentity, acc.ExpiryMS, days, o.VolumeGB)
		if err != nil {
			log.Printf("order #%d renew error: %v", o.ID, err)
			http.Redirect(w, r, "/orders?msg="+url.QueryEscape("خطا در تمدید: "+err.Error()), http.StatusSeeOther)
			return
		}
		_ = s.store.UpdateAccountExpiryAndVolume(r.Context(), acc.ID, newExp, o.VolumeGB)
		_ = s.store.SetOrderStatus(r.Context(), o.ID, "paid")
		if s.notifier != nil {
			s.notifier.NotifyUser(o.TelegramID, fmt.Sprintf("✅ اشتراک %s شما با موفقیت تمدید شد.", acc.Username))
		}
		http.Redirect(w, r, "/orders?msg="+url.QueryEscape("تمدید انجام شد"), http.StatusSeeOther)
		return
	}

	effCfg := s.effectiveConfig(r.Context())
	res, err := service.ProvisionOrderAccounts(r.Context(), s.panel, s.store, effCfg, o)
	if err != nil {
		log.Printf("order #%d provision error: %v", o.ID, err)
		_ = s.store.SetOrderStatus(r.Context(), o.ID, "failed")
		http.Redirect(w, r, "/orders?msg="+url.QueryEscape("خطا در ساخت اکانت: "+err.Error()), http.StatusSeeOther)
		return
	}
	_ = s.store.SetOrderStatus(r.Context(), o.ID, "paid")
	s.rewardReferral(r.Context(), o)

	if s.notifier != nil {
		s.notifier.NotifyProvisioned(o.TelegramID, res)
	}
	http.Redirect(w, r, "/orders?msg=سفارش+تأیید+و+اکانت+ساخته+شد", http.StatusSeeOther)
}

func (s *Server) handleOrderReject(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Redirect(w, r, "/orders", http.StatusSeeOther)
		return
	}
	oid, _ := strconv.ParseInt(r.FormValue("id"), 10, 64)
	if o, err := s.store.GetOrder(r.Context(), oid); err == nil {
		_ = s.store.SetOrderStatus(r.Context(), oid, "rejected")
		if s.notifier != nil {
			s.notifier.NotifyUser(o.TelegramID, fmt.Sprintf("❌ سفارش #%d توسط مدیریت رد شد.", o.ID))
		}
	}
	http.Redirect(w, r, "/orders?msg=سفارش+رد+شد", http.StatusSeeOther)
}

func (s *Server) handleOrderReceipt(w http.ResponseWriter, r *http.Request) {
	oid, _ := strconv.ParseInt(r.URL.Query().Get("id"), 10, 64)
	if oid <= 0 {
		http.NotFound(w, r)
		return
	}
	path := filepath.Join(filepath.Dir(s.cfg.DatabasePath), "receipts", fmt.Sprintf("order-%d.jpg", oid))
	if _, err := os.Stat(path); err != nil {
		http.NotFound(w, r)
		return
	}
	http.ServeFile(w, r, path)
}

func (s *Server) handleAccounts(w http.ResponseWriter, r *http.Request) {
	accounts, _ := s.store.ListAllAccounts(r.Context(), 200)
	s.renderPage(w, r, "accounts", map[string]any{
		"Accounts": accounts,
		"Flash":    r.URL.Query().Get("msg"),
	})
}

func (s *Server) handleAccountDelete(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Redirect(w, r, "/accounts", http.StatusSeeOther)
		return
	}
	aid, _ := strconv.ParseInt(r.FormValue("id"), 10, 64)
	if acc, err := s.store.GetAccount(r.Context(), aid); err == nil {
		if s.panel != nil {
			_ = s.panel.DeleteClientByEmail(r.Context(), acc.Username, acc.InboundID, acc.PanelIdentity)
		}
		_ = s.store.DeleteAccount(r.Context(), aid)
	}
	http.Redirect(w, r, "/accounts?msg=اکانت+حذف+شد", http.StatusSeeOther)
}

func (s *Server) handlePlans(w http.ResponseWriter, r *http.Request) {
	plans, _ := s.store.ListPlans(r.Context(), false)
	dyns, _ := s.store.ListDynamicServices(r.Context(), false)
	allInbounds, panelErr := s.fetchLiveInbounds(r.Context())
	var supportedInbounds []xui.Inbound
	for _, inb := range allInbounds {
		if service.IsSupportedProtocol(inb.Protocol) {
			supportedInbounds = append(supportedInbounds, inb)
		}
	}
	s.renderPage(w, r, "plans", map[string]any{
		"Plans":    plans,
		"Dynamics": dyns,
		"Inbounds": supportedInbounds,
		"PanelErr": panelErr,
		"Flash":    r.URL.Query().Get("msg"),
	})
}

func (s *Server) handlePlanCreate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Redirect(w, r, "/plans", http.StatusSeeOther)
		return
	}
	vol, _ := strconv.Atoi(r.FormValue("volume_gb"))
	days, _ := strconv.Atoi(r.FormValue("duration_days"))
	limitIP, _ := strconv.Atoi(r.FormValue("limit_ip"))
	price, _ := strconv.ParseInt(r.FormValue("price"), 10, 64)
	priceUSD, _ := strconv.ParseFloat(r.FormValue("price_usd"), 64)
	baseTitle := strings.TrimSpace(r.FormValue("title"))
	baseCode := strings.TrimSpace(r.FormValue("code"))

	if baseTitle == "" {
		http.Redirect(w, r, "/plans?msg=عنوان+پلن+الزامی+است", http.StatusSeeOther)
		return
	}

	rawIDs := r.Form["inbound_ids"]
	var inboundIDs []int
	for _, raw := range rawIDs {
		if id, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil && id > 0 {
			inboundIDs = append(inboundIDs, id)
		}
	}
	if len(inboundIDs) == 0 {
		if fallbackID, err := strconv.Atoi(strings.TrimSpace(r.FormValue("inbound_id"))); err == nil && fallbackID > 0 {
			inboundIDs = append(inboundIDs, fallbackID)
		}
	}
	if len(inboundIDs) == 0 {
		http.Redirect(w, r, "/plans?msg=حداقل+یک+Inbound+انتخاب+کنید", http.StatusSeeOther)
		return
	}

	liveMap := make(map[int]xui.Inbound)
	liveList, _ := s.fetchLiveInbounds(r.Context())
	for _, inb := range liveList {
		liveMap[inb.ID] = inb
	}

	var validIDs []string
	protoSet := make(map[string]bool)
	var firstID int
	var lastProto string
	for _, iid := range inboundIDs {
		inb, ok := liveMap[iid]
		protocol := strings.ToLower(strings.TrimSpace(inb.Protocol))
		if !ok || !service.IsSupportedProtocol(protocol) {
			continue
		}
		if firstID == 0 {
			firstID = iid
		}
		validIDs = append(validIDs, strconv.Itoa(iid))
		protoSet[protocol] = true
		lastProto = protocol
	}
	if len(validIDs) == 0 {
		http.Redirect(w, r, "/plans?msg=خطا+در+ثبت+پلن+برای+Inboundهای+انتخابی", http.StatusSeeOther)
		return
	}

	planProto := lastProto
	if len(protoSet) > 1 {
		planProto = "multi"
	}
	code := baseCode
	if code == "" {
		code = fmt.Sprintf("plan-%d", time.Now().Unix()%100000)
	}

	if _, err := s.store.CreatePlan(r.Context(), store.Plan{
		Code:         code,
		Title:        baseTitle,
		Protocol:     planProto,
		VolumeGB:     vol,
		DurationDays: days,
		LimitIP:      limitIP,
		Price:        price,
		PriceUSD:     priceUSD,
		InboundID:    firstID,
		InboundIDs:   strings.Join(validIDs, ","),
	}); err != nil {
		http.Redirect(w, r, "/plans?msg=خطا+در+ثبت+پلن", http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/plans?msg=پلن+جدید+با+موفقیت+ثبت+شد", http.StatusSeeOther)
}

func (s *Server) handlePlanEdit(w http.ResponseWriter, r *http.Request) {
	idStr := r.URL.Query().Get("id")
	if r.Method == http.MethodPost {
		idStr = r.FormValue("id")
	}
	pid, _ := strconv.ParseInt(idStr, 10, 64)
	plan, err := s.store.GetPlan(r.Context(), pid)
	if err != nil {
		http.Redirect(w, r, "/plans?msg=پلن+یافت+نشد", http.StatusSeeOther)
		return
	}

	allInbounds, panelErr := s.fetchLiveInbounds(r.Context())
	var supportedInbounds []xui.Inbound
	liveMap := make(map[int]xui.Inbound)
	for _, inb := range allInbounds {
		liveMap[inb.ID] = inb
		if service.IsSupportedProtocol(inb.Protocol) {
			supportedInbounds = append(supportedInbounds, inb)
		}
	}

	if r.Method == http.MethodPost {
		vol, _ := strconv.Atoi(r.FormValue("volume_gb"))
		days, _ := strconv.Atoi(r.FormValue("duration_days"))
		limitIP, _ := strconv.Atoi(r.FormValue("limit_ip"))
		price, _ := strconv.ParseInt(r.FormValue("price"), 10, 64)
		priceUSD, _ := strconv.ParseFloat(r.FormValue("price_usd"), 64)
		title := strings.TrimSpace(r.FormValue("title"))
		code := strings.TrimSpace(r.FormValue("code"))
		if code == "" {
			code = plan.Code
		}
		var inboundIDs []int
		for _, raw := range r.Form["inbound_ids"] {
			if id, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil && id > 0 {
				inboundIDs = append(inboundIDs, id)
			}
		}
		if len(inboundIDs) == 0 {
			if fallbackID, err := strconv.Atoi(strings.TrimSpace(r.FormValue("inbound_id"))); err == nil && fallbackID > 0 {
				inboundIDs = append(inboundIDs, fallbackID)
			}
		}
		var validIDs []string
		protoSet := make(map[string]bool)
		var firstID int
		var lastProto string
		for _, iid := range inboundIDs {
			inb, ok := liveMap[iid]
			p := strings.ToLower(strings.TrimSpace(inb.Protocol))
			if !ok || !service.IsSupportedProtocol(p) {
				continue
			}
			if firstID == 0 {
				firstID = iid
			}
			validIDs = append(validIDs, strconv.Itoa(iid))
			protoSet[p] = true
			lastProto = p
		}
		if len(validIDs) == 0 || title == "" {
			http.Redirect(w, r, fmt.Sprintf("/plans/edit?id=%d&msg=اطلاعات+نامعتبر+است", pid), http.StatusSeeOther)
			return
		}
		planProto := lastProto
		if len(protoSet) > 1 {
			planProto = "multi"
		}
		if err := s.store.UpdatePlan(r.Context(), store.Plan{
			ID:           pid,
			Code:         code,
			Title:        title,
			Protocol:     planProto,
			VolumeGB:     vol,
			DurationDays: days,
			LimitIP:      limitIP,
			Price:        price,
			PriceUSD:     priceUSD,
			InboundID:    firstID,
			InboundIDs:   strings.Join(validIDs, ","),
		}); err != nil {
			http.Redirect(w, r, fmt.Sprintf("/plans/edit?id=%d&msg=خطا+در+بروزرسانی+پلن", pid), http.StatusSeeOther)
			return
		}
		http.Redirect(w, r, "/plans?msg=پلن+با+موفقیت+ویرایش+شد", http.StatusSeeOther)
		return
	}

	selectedMap := make(map[int]bool)
	for _, id := range store.ParseInboundIDs(plan.InboundIDs, plan.InboundID) {
		selectedMap[id] = true
	}
	s.renderPage(w, r, "plan_edit", map[string]any{
		"Plan":     plan,
		"Inbounds": supportedInbounds,
		"Selected": selectedMap,
		"PanelErr": panelErr,
		"Flash":    r.URL.Query().Get("msg"),
	})
}

func (s *Server) handlePlanToggle(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		pid, _ := strconv.ParseInt(r.FormValue("id"), 10, 64)
		_ = s.store.TogglePlan(r.Context(), pid)
	}
	http.Redirect(w, r, "/plans", http.StatusSeeOther)
}

func (s *Server) handlePlanDelete(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		pid, _ := strconv.ParseInt(r.FormValue("id"), 10, 64)
		_ = s.store.DeletePlan(r.Context(), pid)
	}
	http.Redirect(w, r, "/plans?msg=پلن+حذف+شد", http.StatusSeeOther)
}

func (s *Server) rewardReferral(ctx context.Context, o *store.Order) {
	if payout, _ := s.store.ProcessReferralForPlanPurchase(ctx, o.TelegramID, o.ID, o.Price, 200000, 10); payout != nil && s.notifier != nil {
		var parts []string
		if payout.GiftAdded > 0 {
			parts = append(parts, fmt.Sprintf("🎁 %d تومان شارژ هدیه غیرقابل برداشت", payout.GiftAdded))
		}
		if payout.CommAdded > 0 {
			parts = append(parts, fmt.Sprintf("💵 %d تومان پورسانت ۱۰٪ (قابل برداشت)", payout.CommAdded))
		}
		if len(parts) > 0 {
			s.notifier.NotifyUser(payout.ReferrerID, "🎉 پاداش دعوت شما ثبت شد:\n"+strings.Join(parts, "\n"))
		}
	}
}

func (s *Server) handleMessaging(w http.ResponseWriter, r *http.Request) {
	tickets, _ := s.store.ListSupportTickets(r.Context())
	var selected *store.SupportTicket
	var msgs []store.SupportMessage
	if tid, err := strconv.ParseInt(r.URL.Query().Get("ticket"), 10, 64); err == nil && tid > 0 {
		selected, msgs, _ = s.store.GetSupportTicket(r.Context(), tid)
	}
	s.renderPage(w, r, "messaging", map[string]any{
		"Tickets":  tickets,
		"Selected": selected,
		"Messages": msgs,
		"Flash":    r.URL.Query().Get("msg"),
	})
}

func (s *Server) handleMessagingDirect(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Redirect(w, r, "/messaging", http.StatusSeeOther)
		return
	}
	targetID, err := strconv.ParseInt(strings.TrimSpace(r.FormValue("telegram_id")), 10, 64)
	msg := strings.TrimSpace(r.FormValue("message"))
	if err != nil || targetID <= 0 || msg == "" {
		http.Redirect(w, r, "/messaging?msg="+url.QueryEscape("آیدی تلگرام یا متن پیام نامعتبر است"), http.StatusSeeOther)
		return
	}
	if s.notifier != nil {
		s.notifier.NotifyUser(targetID, msg)
	}
	http.Redirect(w, r, "/messaging?msg="+url.QueryEscape(fmt.Sprintf("پیام به کاربر %d ارسال شد", targetID)), http.StatusSeeOther)
}

func (s *Server) handleMessagingBroadcast(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Redirect(w, r, "/messaging", http.StatusSeeOther)
		return
	}
	msg := strings.TrimSpace(r.FormValue("message"))
	if msg == "" {
		http.Redirect(w, r, "/messaging?msg="+url.QueryEscape("متن پیام همگانی خالی است"), http.StatusSeeOther)
		return
	}
	ids, _ := s.store.AllUserIDs(r.Context())
	if s.notifier != nil {
		for _, id := range ids {
			s.notifier.NotifyUser(id, msg)
		}
	}
	http.Redirect(w, r, "/messaging?msg="+url.QueryEscape(fmt.Sprintf("پیام همگانی به %d کاربر ارسال شد", len(ids))), http.StatusSeeOther)
}

func (s *Server) handleUsers(w http.ResponseWriter, r *http.Request) {
	users, _ := s.store.ListUsers(r.Context(), 200)
	s.renderPage(w, r, "users", map[string]any{
		"Users": users,
	})
}

func (s *Server) handleSettings(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		updates := map[string]string{
			"card_number":           strings.TrimSpace(r.FormValue("card_number")),
			"cardholder_name":       strings.TrimSpace(r.FormValue("cardholder_name")),
			"card_bank_name":        strings.TrimSpace(r.FormValue("card_bank_name")),
			"payment_instructions":  strings.TrimSpace(r.FormValue("payment_instructions")),
			"test_inbound_id":       strings.TrimSpace(r.FormValue("test_inbound_id")),
			"vpn_public_host":       strings.TrimSpace(r.FormValue("vpn_public_host")),
			"xui_sub_url":           strings.TrimRight(strings.TrimSpace(r.FormValue("xui_sub_url")), "/"),
			"oxapay_sandbox":        boolFormStr(r.FormValue("oxapay_sandbox") == "on"),
			"oxapay_fee_by_payer":   boolFormStr(r.FormValue("oxapay_fee_by_payer") == "on"),
			"stars_enabled":         boolFormStr(r.FormValue("stars_enabled") == "on"),
			"stars_per_usd":         strings.TrimSpace(r.FormValue("stars_per_usd")),
			"referral_reward_toman": strings.TrimSpace(r.FormValue("referral_reward_toman")),
			"tutorial_text":         strings.TrimSpace(r.FormValue("tutorial_text")),
		}
		if key := strings.TrimSpace(r.FormValue("oxapay_merchant_api_key")); key != "" {
			updates["oxapay_merchant_api_key"] = key
		}
		if err := s.store.SetSettingsBulk(r.Context(), updates); err != nil {
			http.Redirect(w, r, "/settings?msg=خطا+در+ذخیره+تنظیمات", http.StatusSeeOther)
			return
		}
		_ = s.store.SaveGatewayConfig(r.Context(), store.GatewayConfig{
			Provider:   "zarinpal",
			MerchantID: strings.TrimSpace(r.FormValue("zarinpal_merchant")),
			Enabled:    r.FormValue("zarinpal_enabled") == "on",
			Sandbox:    r.FormValue("zarinpal_sandbox") == "on",
		})
		_ = s.store.SaveGatewayConfig(r.Context(), store.GatewayConfig{
			Provider:   "zibal",
			MerchantID: strings.TrimSpace(r.FormValue("zibal_merchant")),
			Enabled:    r.FormValue("zibal_enabled") == "on",
			Sandbox:    r.FormValue("zibal_sandbox") == "on",
		})
		http.Redirect(w, r, "/settings?msg=تنظیمات+با+موفقیت+ذخیره+شد", http.StatusSeeOther)
		return
	}

	eff := s.effectiveConfig(r.Context())
	testInboundID, _ := s.store.GetSetting(r.Context(), "test_inbound_id")
	starsEnabled, _ := s.store.GetSetting(r.Context(), "stars_enabled")
	starsPerUSD, _ := s.store.GetSetting(r.Context(), "stars_per_usd")
	if starsPerUSD == "" {
		starsPerUSD = "77"
	}
	refReward, _ := s.store.GetSetting(r.Context(), "referral_reward_toman")
	tutorialText, _ := s.store.GetSetting(r.Context(), "tutorial_text")
	zp, _ := s.store.GetGatewayConfig(r.Context(), "zarinpal")
	zb, _ := s.store.GetGatewayConfig(r.Context(), "zibal")

	allInbounds, panelErr := s.fetchLiveInbounds(r.Context())
	var supportedInbounds []xui.Inbound
	for _, inb := range allInbounds {
		if service.IsSupportedProtocol(inb.Protocol) {
			supportedInbounds = append(supportedInbounds, inb)
		}
	}
	oxaMask := ""
	if eff.OxaPayAPIKey != "" {
		if len(eff.OxaPayAPIKey) > 6 {
			oxaMask = eff.OxaPayAPIKey[:4] + "••••" + eff.OxaPayAPIKey[len(eff.OxaPayAPIKey)-2:]
		} else {
			oxaMask = "تنظیم شده"
		}
	}

	s.renderPage(w, r, "settings", map[string]any{
		"Cfg":           eff,
		"OxaMask":       oxaMask,
		"TestInboundID": testInboundID,
		"StarsEnabled":  starsEnabled == "true",
		"StarsPerUSD":   starsPerUSD,
		"RefReward":     refReward,
		"TutorialText":  tutorialText,
		"ZarinPal":      zp,
		"Zibal":         zb,
		"Inbounds":      supportedInbounds,
		"PanelErr":      panelErr,
		"Flash":         r.URL.Query().Get("msg"),
	})
}

func boolFormStr(v bool) string {
	if v {
		return "true"
	}
	return "false"
}

const templatesHTML = `
{{define "head"}}<!doctype html>
<html lang="fa" dir="rtl">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>پنل مدیریت 3x-ui Sales Bot</title>
<style>
  :root{--bg:#0f172a;--card:#1e293b;--border:#334155;--text:#e2e8f0;--muted:#94a3b8;--accent:#38bdf8;--ok:#22c55e;--bad:#ef4444;--warn:#f59e0b}
  *{box-sizing:border-box}
  body{margin:0;font-family:tahoma,system-ui,-apple-system,sans-serif;background:var(--bg);color:var(--text);line-height:1.6}
  a{color:var(--accent);text-decoration:none}
  .nav{background:var(--card);border-bottom:1px solid var(--border);padding:12px 20px;display:flex;flex-wrap:wrap;gap:14px;align-items:center;justify-content:space-between}
  .nav-links{display:flex;flex-wrap:wrap;gap:10px;align-items:center}
  .nav-links a{padding:6px 12px;border-radius:8px;color:var(--text);font-size:14px}
  .nav-links a.active,.nav-links a:hover{background:#0ea5e922;color:var(--accent)}
  .wrap{max-width:1200px;margin:24px auto;padding:0 16px}
  .grid{display:grid;grid-template-columns:repeat(auto-fit,minmax(190px,1fr));gap:14px;margin-bottom:24px}
  .card{background:var(--card);border:1px solid var(--border);border-radius:12px;padding:18px;margin-bottom:18px}
  .stat-val{font-size:24px;font-weight:700;color:var(--accent);margin-top:6px}
  .muted{color:var(--muted);font-size:12px}
  table{width:100%;border-collapse:collapse;background:var(--card);border-radius:12px;overflow:hidden;border:1px solid var(--border)}
  th,td{padding:10px 12px;border-bottom:1px solid var(--border);text-align:right;font-size:13px}
  th{background:#0f172a88;color:var(--muted)}
  .btn{border:0;border-radius:8px;padding:8px 14px;cursor:pointer;font-family:inherit;font-size:13px;color:#fff;background:#0284c7}
  .btn-sm{padding:5px 10px;font-size:12px}
  .btn-ok{background:var(--ok)} .btn-bad{background:var(--bad)} .btn-warn{background:var(--warn)} .btn-ghost{background:#334155}
  input,select,textarea{width:100%;background:#0f172a;border:1px solid var(--border);color:var(--text);padding:9px 10px;border-radius:8px;font-family:inherit;font-size:13px}
  .field{display:flex;flex-direction:column;gap:5px}
  .field label{font-size:12px;color:#cbd5e1;font-weight:600}
  .flash{background:#0ea5e922;border:1px solid var(--accent);padding:10px 14px;border-radius:10px;margin-bottom:16px}
  .err{background:#ef444422;border:1px solid var(--bad);padding:10px 14px;border-radius:10px;margin-bottom:16px}
  .form-grid{display:grid;grid-template-columns:repeat(auto-fit,minmax(190px,1fr));gap:14px;margin-top:12px}
  .badge{display:inline-block;padding:2px 8px;border-radius:999px;font-size:12px;background:#334155}
  .badge-ok{background:#22c55e22;color:var(--ok)} .badge-bad{background:#ef444422;color:var(--bad)} .badge-warn{background:#f59e0b22;color:var(--warn)}
  .inbound-picker{border:1px solid var(--border);border-radius:10px;background:#0f172a;padding:12px;margin-top:14px}
  .inbound-list{max-height:220px;overflow-y:auto;display:grid;grid-template-columns:repeat(auto-fill,minmax(260px,1fr));gap:8px;margin-top:10px}
  .inbound-item{display:flex;align-items:center;gap:8px;padding:8px 10px;border:1px solid var(--border);border-radius:8px;background:var(--card);cursor:pointer;font-size:13px}
  .inbound-item input[type=checkbox]{width:auto;margin:0;accent-color:var(--accent)}
  .check-row{display:flex;align-items:center;gap:8px;margin-top:8px;font-size:13px}
  .check-row input[type=checkbox]{width:auto;margin:0;accent-color:var(--accent)}
  .actions{display:flex;gap:6px;flex-wrap:wrap;align-items:center}
</style>
</head>
<body>
<nav class="nav">
  <div class="nav-links">
    <strong>3x-ui Sales Panel</strong>
    <a href="/" class="{{if eq .Active "dashboard"}}active{{end}}">داشبورد</a>
    <a href="/orders" class="{{if eq .Active "orders"}}active{{end}}">سفارش‌ها</a>
    <a href="/accounts" class="{{if eq .Active "accounts"}}active{{end}}">اکانت‌ها</a>
    <a href="/plans" class="{{if eq .Active "plans"}}active{{end}}">پلن‌ها</a>
    <a href="/discounts" class="{{if eq .Active "discounts"}}active{{end}}">تخفیف‌ها</a>
    <a href="/resellers" class="{{if eq .Active "resellers"}}active{{end}}">نمایندگان</a>
    <a href="/support" class="{{if eq .Active "support"}}active{{end}}">پشتیبانی</a>
    <a href="/messaging" class="{{if eq .Active "messaging"}}active{{end}}">پیام‌رسانی</a>
    <a href="/users" class="{{if eq .Active "users"}}active{{end}}">کاربران</a>
    <a href="/staff" class="{{if eq .Active "staff"}}active{{end}}">کارمندان و بکاپ</a>
    <a href="/settings" class="{{if eq .Active "settings"}}active{{end}}">تنظیمات</a>
  </div>
  <form method="post" action="/logout" style="margin:0">
    <input type="hidden" name="csrf" value="{{.CSRF}}">
    <button class="btn btn-bad btn-sm" type="submit">خروج</button>
  </form>
</nav>
<div class="wrap">
{{end}}

{{define "foot"}}</div></body></html>{{end}}

{{define "login"}}<!doctype html>
<html lang="fa" dir="rtl"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>ورود به پنل مدیریت</title>
<style>
  body{margin:0;min-height:100vh;display:flex;align-items:center;justify-content:center;background:#0f172a;color:#e2e8f0;font-family:tahoma,sans-serif}
  .box{width:100%;max-width:380px;background:#1e293b;border:1px solid #334155;border-radius:14px;padding:24px}
  label{display:block;font-size:13px;color:#cbd5e1;margin-bottom:4px}
  input{width:100%;margin:0 0 14px;padding:10px;border-radius:8px;border:1px solid #334155;background:#0f172a;color:#fff;box-sizing:border-box}
  button{width:100%;padding:10px;border:0;border-radius:8px;background:#0284c7;color:#fff;font-size:15px;cursor:pointer}
  .err{background:#ef444422;border:1px solid #ef4444;padding:8px 12px;border-radius:8px;margin-bottom:12px;font-size:13px}
</style></head><body>
<form class="box" method="post" action="/login">
  <h3 style="margin-top:0">ورود به پنل مدیریت ربات 3x-ui</h3>
  {{if .Error}}<div class="err">{{.Error}}</div>{{end}}
  <label>نام کاربری</label><input name="username" required autocomplete="username">
  <label>رمز عبور</label><input name="password" type="password" required autocomplete="current-password">
  <button type="submit">ورود</button>
</form></body></html>{{end}}

{{define "dashboard"}}{{template "head" .}}
<div class="grid">
  <div class="card"><div class="muted">کل کاربران</div><div class="stat-val">{{.Stats.UsersCount}}</div></div>
  <div class="card"><div class="muted">اکانت‌های فعال</div><div class="stat-val">{{.Stats.ActiveAccs}}</div></div>
  <div class="card"><div class="muted">سفارش‌های موفق</div><div class="stat-val">{{.Stats.PaidOrders}}</div></div>
  <div class="card"><div class="muted">در انتظار بررسی</div><div class="stat-val">{{.Stats.PendingOrders}}</div></div>
  <div class="card"><div class="muted">مجموع فروش (تومان)</div><div class="stat-val">{{.Stats.TotalRevenue}}</div></div>
</div>
<h3>وضعیت Inboundهای پنل 3x-ui</h3>
{{if .PanelErr}}<div class="err">خطا در ارتباط با 3x-ui: {{.PanelErr}}</div>{{end}}
<table>
  <thead><tr><th>ID</th><th>عنوان</th><th>پروتکل</th><th>پورت</th><th>وضعیت</th></tr></thead>
  <tbody>
  {{range .Inbounds}}
    <tr>
      <td>{{.ID}}</td><td>{{.Remark}}</td><td>{{upper .Protocol}}</td><td>{{.Port}}</td>
      <td>{{if .Enable}}<span class="badge badge-ok">فعال</span>{{else}}<span class="badge badge-bad">غیرفعال</span>{{end}}</td>
    </tr>
  {{else}}<tr><td colspan="5" class="muted">موردی یافت نشد.</td></tr>{{end}}
  </tbody>
</table>
{{template "foot" .}}{{end}}

{{define "orders"}}{{template "head" .}}
{{if .Flash}}<div class="flash">{{.Flash}}</div>{{end}}
<div style="display:flex;justify-content:space-between;align-items:center;margin-bottom:12px">
  <h3 style="margin:0">سفارش‌ها</h3>
  <a class="btn btn-sm" href="/reports/export.csv">📥 خروجی Excel / CSV</a>
</div>
<table>
  <thead><tr><th>#</th><th>کاربر</th><th>نام کاربری</th><th>پروتکل</th><th>حجم / مدت</th><th>مبلغ (تومان)</th><th>وضعیت</th><th>عملیات</th></tr></thead>
  <tbody>
  {{range .Orders}}
    <tr>
      <td>{{.ID}}</td><td>{{.TelegramID}}</td><td>{{.Username}}</td><td>{{upper .Protocol}}</td>
      <td>{{fmtVol .VolumeGB}} / {{.DurationDays}} روز</td><td>{{.Price}}</td>
      <td><span class="badge">{{.Status}}</span></td>
      <td><div class="actions">
        {{if .ReceiptFileID}}<a class="btn btn-sm btn-ghost" href="/orders/receipt?id={{.ID}}" target="_blank">🖼️ رسید</a>{{end}}
        {{if or (eq .Status "review") (eq .Status "awaiting_receipt") (eq .Status "failed")}}
        <form method="post" action="/orders/approve" style="margin:0">
          <input type="hidden" name="csrf" value="{{$.CSRF}}"><input type="hidden" name="id" value="{{.ID}}">
          <button class="btn btn-ok btn-sm" type="submit">تأیید و ساخت</button>
        </form>
        <form method="post" action="/orders/reject" style="margin:0">
          <input type="hidden" name="csrf" value="{{$.CSRF}}"><input type="hidden" name="id" value="{{.ID}}">
          <button class="btn btn-bad btn-sm" type="submit">رد</button>
        </form>
        {{end}}
      </div></td>
    </tr>
  {{else}}<tr><td colspan="8" class="muted">سفارشی ثبت نشده است.</td></tr>{{end}}
  </tbody>
</table>
{{template "foot" .}}{{end}}

{{define "accounts"}}{{template "head" .}}
{{if .Flash}}<div class="flash">{{.Flash}}</div>{{end}}
<h3>اکانت‌های ساخته‌شده</h3>
<table>
  <thead><tr><th>#</th><th>کاربر</th><th>نام کاربری</th><th>پروتکل</th><th>Inbound</th><th>حجم</th><th>انقضا</th><th>وضعیت</th><th>عملیات</th></tr></thead>
  <tbody>
  {{range .Accounts}}
    <tr>
      <td>{{.ID}}</td><td>{{.TelegramID}}</td><td>{{.Username}}</td><td>{{upper .Protocol}}</td><td>{{.InboundID}}</td>
      <td>{{fmtVol .VolumeGB}}</td><td>{{fmtTime .ExpiryMS}}</td><td><span class="badge badge-ok">{{.Status}}</span></td>
      <td>
        <form method="post" action="/accounts/delete" style="margin:0">
          <input type="hidden" name="csrf" value="{{$.CSRF}}"><input type="hidden" name="id" value="{{.ID}}">
          <button class="btn btn-bad btn-sm" type="submit">حذف</button>
        </form>
      </td>
    </tr>
  {{else}}<tr><td colspan="9" class="muted">اکانتی وجود ندارد.</td></tr>{{end}}
  </tbody>
</table>
{{template "foot" .}}{{end}}

{{define "plans"}}{{template "head" .}}
{{if .Flash}}<div class="flash">{{.Flash}}</div>{{end}}
{{if .PanelErr}}<div class="err">خطا در دریافت Inboundهای 3x-ui: {{.PanelErr}}</div>{{end}}
<div class="card">
  <h3 style="margin:0 0 8px 0">افزودن پلن جدید</h3>
  <p class="muted" style="margin:0 0 12px 0">پروتکل هر پلن به‌صورت خودکار از Inboundهای انتخاب‌شده در پنل 3x-ui خوانده می‌شود.</p>
  <form method="post" action="/plans/create">
    <input type="hidden" name="csrf" value="{{.CSRF}}">
    <div class="form-grid">
      <div class="field">
        <label for="f_title">عنوان پلن (نمایش به مشتری)</label>
        <input id="f_title" name="title" required>
      </div>
      <div class="field">
        <label for="f_code">کد یکتای پلن (اختیاری)</label>
        <input id="f_code" name="code">
      </div>
      <div class="field">
        <label for="f_vol">حجم به گیگابایت (۰ = نامحدود)</label>
        <input id="f_vol" name="volume_gb" type="number" min="0" value="0" required>
      </div>
      <div class="field">
        <label for="f_days">مدت اعتبار (روز)</label>
        <input id="f_days" name="duration_days" type="number" min="1" value="30" required>
      </div>
      <div class="field">
        <label for="f_ip">محدودیت کاربر همزمان (Limit IP)</label>
        <input id="f_ip" name="limit_ip" type="number" min="1" value="2" required>
      </div>
      <div class="field">
        <label for="f_price">قیمت به تومان</label>
        <input id="f_price" name="price" type="number" min="0" value="250000" required>
      </div>
      <div class="field">
        <label for="f_usd">قیمت به دلار (برای OxaPay)</label>
        <input id="f_usd" name="price_usd" type="number" min="0" step="0.01" value="1">
      </div>
    </div>

    <div class="inbound-picker">
      <div style="display:flex;flex-wrap:wrap;gap:10px;align-items:center;justify-content:space-between">
        <div class="field" style="flex:1;min-width:220px">
          <label for="inb_search">انتخاب Inboundهای 3x-ui (چندانتخابی + جستجو)</label>
          <input id="inb_search" type="search" oninput="filterInbounds(this.value)">
        </div>
        <div style="display:flex;gap:8px;align-self:flex-end">
          <button type="button" class="btn btn-ghost btn-sm" onclick="toggleAllInbounds(true)">انتخاب همه</button>
          <button type="button" class="btn btn-ghost btn-sm" onclick="toggleAllInbounds(false)">پاک کردن انتخاب</button>
        </div>
      </div>

      {{if .Inbounds}}
      <div class="inbound-list" id="inbound_list">
        {{range .Inbounds}}
        <label class="inbound-item" data-search="{{.ID}} {{.Remark}} {{.Protocol}} {{.Port}}">
          <input type="checkbox" name="inbound_ids" value="{{.ID}}">
          <div>
            <div><strong>#{{.ID}} — {{if .Remark}}{{.Remark}}{{else}}بدون نام{{end}}</strong></div>
            <div class="muted">{{upper .Protocol}} • پورت {{.Port}} • {{if .Enable}}فعال{{else}}غیرفعال{{end}}</div>
          </div>
        </label>
        {{end}}
      </div>
      {{else}}
      <div class="field" style="margin-top:10px">
        <label for="f_inb_manual">شناسه Inbound (دستی در صورت عدم دسترسی به پنل)</label>
        <input id="f_inb_manual" name="inbound_id" type="number" min="1" value="3">
      </div>
      {{end}}
    </div>

    <div style="margin-top:14px">
      <button class="btn" type="submit">ذخیره پلن برای Inboundهای انتخاب‌شده</button>
    </div>
  </form>
</div>

<table>
  <thead><tr><th>کد</th><th>عنوان</th><th>پروتکل</th><th>حجم / مدت</th><th>IP</th><th>تومان / دلار</th><th>Inbound</th><th>وضعیت</th><th>عملیات</th></tr></thead>
  <tbody>
  {{range .Plans}}
    <tr>
      <td>{{.Code}}</td><td>{{.Title}}</td><td>{{upper .Protocol}}</td>
      <td>{{fmtVol .VolumeGB}} / {{.DurationDays}} روز</td><td>{{.LimitIP}}</td>
      <td>{{.Price}} / ${{.PriceUSD}}</td><td>{{.InboundIDs}}</td>
      <td>{{if .Enabled}}<span class="badge badge-ok">فعال</span>{{else}}<span class="badge badge-bad">غیرفعال</span>{{end}}</td>
      <td><div class="actions">
        <a class="btn btn-sm" href="/plans/edit?id={{.ID}}">✏️ ویرایش</a>
        <form method="post" action="/plans/toggle" style="margin:0">
          <input type="hidden" name="csrf" value="{{$.CSRF}}"><input type="hidden" name="id" value="{{.ID}}">
          <button class="btn btn-warn btn-sm" type="submit">تغییر وضعیت</button>
        </form>
        <form method="post" action="/plans/delete" style="margin:0">
          <input type="hidden" name="csrf" value="{{$.CSRF}}"><input type="hidden" name="id" value="{{.ID}}">
          <button class="btn btn-bad btn-sm" type="submit">حذف</button>
        </form>
      </div></td>
    </tr>
  {{else}}<tr><td colspan="9" class="muted">پلنی ثبت نشده است.</td></tr>{{end}}
  </tbody>
</table>

<div class="card" style="margin-top:24px">
  <h3 style="margin:0 0 8px 0">افزودن سرویس حجم دلخواه (Dynamic Service)</h3>
  <form method="post" action="/dynamic/create">
    <input type="hidden" name="csrf" value="{{.CSRF}}">
    <div class="form-grid">
      <div class="field"><label>عنوان سرویس</label><input name="title" required></div>
      <div class="field"><label>قیمت هر گیگ (تومان)</label><input name="price_per_gb" type="number" min="1" value="5000" required></div>
      <div class="field"><label>قیمت هر گیگ (دلار - اختیاری)</label><input name="price_usd_per_gb" type="number" min="0" step="0.01" value="0"></div>
      <div class="field"><label>مدت اعتبار (روز)</label><input name="duration_days" type="number" min="1" value="30" required></div>
      <div class="field"><label>حداقل حجم (GB)</label><input name="min_gb" type="number" min="1" value="5" required></div>
      <div class="field"><label>حداکثر حجم (GB)</label><input name="max_gb" type="number" min="1" value="500" required></div>
      <div class="field"><label>محدودیت کاربر (Limit IP)</label><input name="limit_ip" type="number" min="1" value="2" required></div>
      <div class="field">
        <label>Inbound پنل 3x-ui</label>
        {{if .Inbounds}}
        <select name="inbound_id">
          {{range .Inbounds}}<option value="{{.ID}}">#{{.ID}} — {{.Remark}} ({{upper .Protocol}})</option>{{end}}
        </select>
        {{else}}<input name="inbound_id" type="number" value="3">{{end}}
      </div>
    </div>
    <div style="margin-top:12px"><button class="btn" type="submit">افزودن سرویس حجمی</button></div>
  </form>
</div>
{{if .Dynamics}}
<table>
  <thead><tr><th>عنوان</th><th>پروتکل</th><th>هر گیگ (تومان/دلار)</th><th>بازه حجم</th><th>مدت</th><th>Inbound</th><th>عملیات</th></tr></thead>
  <tbody>
  {{range .Dynamics}}
    <tr>
      <td>{{.Title}}</td><td>{{upper .Protocol}}</td><td>{{.PricePerGB}} / ${{.PriceUSDPerGB}}</td>
      <td>{{.MinGB}} تا {{.MaxGB}} GB</td><td>{{.DurationDays}} روز</td><td>{{.InboundID}}</td>
      <td><form method="post" action="/dynamic/delete" style="margin:0"><input type="hidden" name="csrf" value="{{$.CSRF}}"><input type="hidden" name="id" value="{{.ID}}"><button class="btn btn-bad btn-sm" type="submit">حذف</button></form></td>
    </tr>
  {{end}}
  </tbody>
</table>
{{end}}

<script>
function filterInbounds(q) {
  q = (q || '').trim().toLowerCase();
  document.querySelectorAll('#inbound_list .inbound-item').forEach(function(el) {
    var hay = (el.getAttribute('data-search') || '').toLowerCase();
    el.style.display = (!q || hay.indexOf(q) !== -1) ? 'flex' : 'none';
  });
}
function toggleAllInbounds(checked) {
  document.querySelectorAll('#inbound_list .inbound-item').forEach(function(el) {
    if (el.style.display !== 'none') {
      var cb = el.querySelector('input[type=checkbox]');
      if (cb) cb.checked = checked;
    }
  });
}
</script>
{{template "foot" .}}{{end}}

{{define "users"}}{{template "head" .}}
<h3>کاربران ربات</h3>
<table>
  <thead><tr><th>Telegram ID</th><th>یوزرنیم</th><th>نام</th><th>تست رایگان</th><th>تاریخ عضویت</th></tr></thead>
  <tbody>
  {{range .Users}}
    <tr>
      <td>{{.TelegramID}}</td><td>@{{.Username}}</td><td>{{.FullName}}</td>
      <td>{{if .TrialClaimed}}دریافت شده{{else}}خیر{{end}}</td><td>{{.CreatedAt}}</td>
    </tr>
  {{else}}<tr><td colspan="5" class="muted">کاربری ثبت نشده است.</td></tr>{{end}}
  </tbody>
</table>
{{template "foot" .}}{{end}}

{{define "settings"}}{{template "head" .}}
{{if .Flash}}<div class="flash">{{.Flash}}</div>{{end}}
{{if .PanelErr}}<div class="err">خطا در ارتباط با 3x-ui: {{.PanelErr}}</div>{{end}}
<form method="post" action="/settings">
  <input type="hidden" name="csrf" value="{{.CSRF}}">

  <div class="card">
    <h3 style="margin-top:0">تنظیمات پرداخت کارت‌به‌کارت</h3>
    <div class="form-grid">
      <div class="field">
        <label for="s_card">شماره کارت</label>
        <input id="s_card" name="card_number" value="{{.Cfg.CardNumber}}">
      </div>
      <div class="field">
        <label for="s_holder">نام صاحب کارت</label>
        <input id="s_holder" name="cardholder_name" value="{{.Cfg.CardholderName}}">
      </div>
      <div class="field">
        <label for="s_bank">نام بانک</label>
        <input id="s_bank" name="card_bank_name" value="{{.Cfg.CardBankName}}">
      </div>
    </div>
    <div class="field" style="margin-top:12px">
      <label for="s_instr">متن راهنمای پرداخت</label>
      <textarea id="s_instr" name="payment_instructions" rows="2">{{.Cfg.PaymentInstructions}}</textarea>
    </div>
  </div>

  <div class="card">
    <h3 style="margin-top:0">تنظیمات درگاه رمزارزی OxaPay</h3>
    <div class="form-grid">
      <div class="field">
        <label for="s_oxa">کلید مرچنت OxaPay {{if .OxaMask}}(فعلی: {{.OxaMask}}){{end}}</label>
        <input id="s_oxa" name="oxapay_merchant_api_key" type="password" value="">
      </div>
    </div>
    <label class="check-row"><input type="checkbox" name="oxapay_fee_by_payer" {{if .Cfg.OxaPayFeeByPayer}}checked{{end}}> کارمزد شبکه بر عهده خریدار باشد</label>
    <label class="check-row"><input type="checkbox" name="oxapay_sandbox" {{if .Cfg.OxaPaySandbox}}checked{{end}}> فعال‌سازی حالت آزمایشی (Sandbox)</label>
  </div>

  <div class="card">
    <h3 style="margin-top:0">تنظیمات پنل 3x-ui و اکانت تست</h3>
    <div class="form-grid">
      <div class="field">
        <label for="s_test_inb">Inbound پیش‌فرض اکانت تست</label>
        {{if .Inbounds}}
        <select id="s_test_inb" name="test_inbound_id">
          <option value="">-- غیرفعال --</option>
          {{range .Inbounds}}
          <option value="{{.ID}}" {{if eq (printf "%d" .ID) $.TestInboundID}}selected{{end}}>#{{.ID}} — {{.Remark}} ({{upper .Protocol}} • {{.Port}})</option>
          {{end}}
        </select>
        {{else}}
        <input id="s_test_inb" name="test_inbound_id" type="number" value="{{.TestInboundID}}">
        {{end}}
      </div>
      <div class="field">
        <label for="s_host">آدرس عمومی سرور VPN (اختیاری)</label>
        <input id="s_host" name="vpn_public_host" value="{{.Cfg.PublicHost}}">
      </div>
      <div class="field">
        <label for="s_sub">آدرس پایه لینک اشتراک (Subscription URL)</label>
        <input id="s_sub" name="xui_sub_url" value="{{.Cfg.XUISubURL}}">
      </div>
    </div>
    <div class="field" style="margin-top:12px">
      <label for="s_tut">متن آموزش اتصال (نمایش با کلیک روی دکمه آموزش اتصال)</label>
      <textarea id="s_tut" name="tutorial_text" rows="4">{{.TutorialText}}</textarea>
    </div>
  </div>

  <div class="card">
    <h3 style="margin-top:0">درگاه‌های پرداخت ریالی و Telegram Stars</h3>
    <div class="form-grid">
      <div class="field">
        <label>کد مرچنت زرین‌پال (ZarinPal)</label>
        <input name="zarinpal_merchant" value="{{.ZarinPal.MerchantID}}">
        <label class="check-row"><input type="checkbox" name="zarinpal_enabled" {{if .ZarinPal.Enabled}}checked{{end}}> فعال‌سازی زرین‌پال</label>
        <label class="check-row"><input type="checkbox" name="zarinpal_sandbox" {{if .ZarinPal.Sandbox}}checked{{end}}> Sandbox زرین‌پال</label>
      </div>
      <div class="field">
        <label>کد مرچنت زیبال (Zibal)</label>
        <input name="zibal_merchant" value="{{.Zibal.MerchantID}}">
        <label class="check-row"><input type="checkbox" name="zibal_enabled" {{if .Zibal.Enabled}}checked{{end}}> فعال‌سازی زیبال</label>
        <label class="check-row"><input type="checkbox" name="zibal_sandbox" {{if .Zibal.Sandbox}}checked{{end}}> Sandbox زیبال</label>
      </div>
      <div class="field">
        <label>تعداد Telegram Stars به ازای هر ۱ دلار (پیش‌فرض 77)</label>
        <input name="stars_per_usd" type="number" min="1" step="0.1" value="{{.StarsPerUSD}}">
        <label class="check-row"><input type="checkbox" name="stars_enabled" {{if .StarsEnabled}}checked{{end}}> فعال‌سازی پرداخت با Stars</label>
      </div>
      <div class="field">
        <label>پاداش دعوت دوستان (تومان)</label>
        <input name="referral_reward_toman" type="number" min="0" value="{{.RefReward}}">
      </div>
    </div>
  </div>

  <button class="btn" type="submit">ذخیره تمام تنظیمات</button>
</form>
{{template "foot" .}}{{end}}

{{define "plan_edit"}}{{template "head" .}}
{{if .Flash}}<div class="flash">{{.Flash}}</div>{{end}}
<div class="card">
  <div style="display:flex;justify-content:space-between;align-items:center;margin-bottom:12px">
    <h3 style="margin:0">ویرایش پلن: {{.Plan.Title}}</h3>
    <a class="btn btn-ghost btn-sm" href="/plans">بازگشت به لیست پلن‌ها</a>
  </div>
  <form method="post" action="/plans/edit">
    <input type="hidden" name="csrf" value="{{.CSRF}}">
    <input type="hidden" name="id" value="{{.Plan.ID}}">
    <div class="form-grid">
      <div class="field"><label>عنوان پلن</label><input name="title" value="{{.Plan.Title}}" required></div>
      <div class="field"><label>کد یکتای پلن</label><input name="code" value="{{.Plan.Code}}" required></div>
      <div class="field"><label>حجم به گیگابایت (۰ = نامحدود)</label><input name="volume_gb" type="number" min="0" value="{{.Plan.VolumeGB}}" required></div>
      <div class="field"><label>مدت اعتبار (روز)</label><input name="duration_days" type="number" min="1" value="{{.Plan.DurationDays}}" required></div>
      <div class="field"><label>محدودیت کاربر همزمان (Limit IP)</label><input name="limit_ip" type="number" min="1" value="{{.Plan.LimitIP}}" required></div>
      <div class="field"><label>قیمت به تومان</label><input name="price" type="number" min="0" value="{{.Plan.Price}}" required></div>
      <div class="field"><label>قیمت به دلار (OxaPay)</label><input name="price_usd" type="number" min="0" step="0.01" value="{{.Plan.PriceUSD}}"></div>
    </div>
    <div class="inbound-picker">
      <div class="field">
        <label>انتخاب Inboundهای 3x-ui (چندانتخابی + جستجو)</label>
        <input type="search" oninput="filterInbounds(this.value)">
      </div>
      {{if .Inbounds}}
      <div class="inbound-list" id="inbound_list">
        {{range .Inbounds}}
        <label class="inbound-item" data-search="{{.ID}} {{.Remark}} {{.Protocol}} {{.Port}}">
          <input type="checkbox" name="inbound_ids" value="{{.ID}}" {{if index $.Selected .ID}}checked{{end}}>
          <div>
            <div><strong>#{{.ID}} — {{if .Remark}}{{.Remark}}{{else}}بدون نام{{end}}</strong></div>
            <div class="muted">{{upper .Protocol}} • پورت {{.Port}} • {{if .Enable}}فعال{{else}}غیرفعال{{end}}</div>
          </div>
        </label>
        {{end}}
      </div>
      {{else}}
      <div class="field" style="margin-top:10px"><label>شناسه Inbound</label><input name="inbound_id" type="number" value="{{.Plan.InboundID}}"></div>
      {{end}}
    </div>
    <div style="margin-top:14px"><button class="btn" type="submit">ذخیره تغییرات پلن</button></div>
  </form>
</div>
<script>
function filterInbounds(q) {
  q = (q || '').trim().toLowerCase();
  document.querySelectorAll('#inbound_list .inbound-item').forEach(function(el) {
    var hay = (el.getAttribute('data-search') || '').toLowerCase();
    el.style.display = (!q || hay.indexOf(q) !== -1) ? 'flex' : 'none';
  });
}
</script>
{{template "foot" .}}{{end}}

{{define "messaging"}}{{template "head" .}}
{{if .Flash}}<div class="flash">{{.Flash}}</div>{{end}}
<div class="grid" style="grid-template-columns:repeat(auto-fit,minmax(320px,1fr))">
  <div class="card">
    <h3 style="margin-top:0">📩 ارسال پیام تکی با آیدی تلگرام</h3>
    <form method="post" action="/messaging/direct">
      <input type="hidden" name="csrf" value="{{.CSRF}}">
      <div class="field"><label>آیدی عددی تلگرام کاربر</label><input name="telegram_id" type="number" required></div>
      <div class="field" style="margin-top:10px"><label>متن پیام</label><textarea name="message" rows="3" required></textarea></div>
      <div style="margin-top:10px"><button class="btn" type="submit">ارسال به کاربر</button></div>
    </form>
  </div>
  <div class="card">
    <h3 style="margin-top:0">📢 ارسال پیام همگانی</h3>
    <form method="post" action="/messaging/broadcast">
      <input type="hidden" name="csrf" value="{{.CSRF}}">
      <div class="field"><label>متن پیام برای تمام کاربران ربات</label><textarea name="message" rows="5" required></textarea></div>
      <div style="margin-top:10px"><button class="btn btn-warn" type="submit">ارسال همگانی</button></div>
    </form>
  </div>
</div>

{{if .Selected}}
<div class="card">
  <h3 style="margin-top:0">💬 چت پشتیبانی — تیکت #{{.Selected.ID}} (کاربر {{.Selected.TelegramID}})</h3>
  {{range .Messages}}
    <div style="padding:8px 12px;margin-bottom:8px;border-radius:8px;background:{{if eq .SenderRole "admin"}}#0ea5e922{{else}}#0f172a{{end}}">
      <div class="muted">{{.SenderRole}} • {{.CreatedAt}}</div>
      <div>{{.Message}}</div>
    </div>
  {{end}}
  <form method="post" action="/support/reply" style="margin-top:10px">
    <input type="hidden" name="csrf" value="{{.CSRF}}"><input type="hidden" name="id" value="{{.Selected.ID}}">
    <div class="field"><label>پاسخ مستقیم به کاربر</label><textarea name="message" rows="3" required></textarea></div>
    <div style="margin-top:10px"><button class="btn btn-ok" type="submit">ارسال پاسخ</button></div>
  </form>
</div>
{{end}}

<h3>درخواست‌های پشتیبانی (چت)</h3>
<table>
  <thead><tr><th>#</th><th>کاربر</th><th>موضوع</th><th>وضعیت</th><th>آخرین بروزرسانی</th><th>عملیات</th></tr></thead>
  <tbody>
  {{range .Tickets}}
    <tr>
      <td>{{.ID}}</td><td>{{.TelegramID}}</td><td>{{.Subject}}</td><td><span class="badge">{{.Status}}</span></td><td>{{.UpdatedAt}}</td>
      <td><div class="actions"><a class="btn btn-sm" href="/messaging?ticket={{.ID}}">باز کردن چت</a></div></td>
    </tr>
  {{else}}<tr><td colspan="6" class="muted">درخواست پشتیبانی وجود ندارد.</td></tr>{{end}}
  </tbody>
</table>
{{template "foot" .}}{{end}}

{{define "discounts"}}{{template "head" .}}
{{if .Flash}}<div class="flash">{{.Flash}}</div>{{end}}
<div class="card">
  <h3 style="margin-top:0">ساخت کد تخفیف جدید</h3>
  <form method="post" action="/discounts/create" class="form-grid">
    <input type="hidden" name="csrf" value="{{.CSRF}}">
    <div class="field"><label>کد تخفیف</label><input name="code" required></div>
    <div class="field"><label>درصد تخفیف (۱ تا ۹۵)</label><input name="percent" type="number" min="1" max="95" required></div>
    <div class="field"><label>سقف استفاده (۰ = نامحدود)</label><input name="max_uses" type="number" min="0" value="0"></div>
    <div class="field"><label>تاریخ انقضا (YYYY-MM-DD اختیاری)</label><input name="expires_at"></div>
    <div style="align-self:end"><button class="btn" type="submit">ساخت کد تخفیف</button></div>
  </form>
</div>
<table>
  <thead><tr><th>کد</th><th>درصد</th><th>استفاده‌شده / سقف</th><th>انقضا</th><th>وضعیت</th><th>عملیات</th></tr></thead>
  <tbody>
  {{range .Discounts}}
    <tr>
      <td><strong>{{.Code}}</strong></td><td>{{.Percent}}%</td><td>{{.UsedCount}} / {{.MaxUses}}</td><td>{{.ExpiresAt}}</td>
      <td>{{if .Enabled}}<span class="badge badge-ok">فعال</span>{{else}}<span class="badge badge-bad">غیرفعال</span>{{end}}</td>
      <td><div class="actions">
        <form method="post" action="/discounts/toggle" style="margin:0"><input type="hidden" name="csrf" value="{{$.CSRF}}"><input type="hidden" name="id" value="{{.ID}}"><button class="btn btn-warn btn-sm" type="submit">تغییر وضعیت</button></form>
        <form method="post" action="/discounts/delete" style="margin:0"><input type="hidden" name="csrf" value="{{$.CSRF}}"><input type="hidden" name="id" value="{{.ID}}"><button class="btn btn-bad btn-sm" type="submit">حذف</button></form>
      </div></td>
    </tr>
  {{else}}<tr><td colspan="6" class="muted">کد تخفیفی وجود ندارد.</td></tr>{{end}}
  </tbody>
</table>
{{template "foot" .}}{{end}}

{{define "resellers"}}{{template "head" .}}
{{if .Flash}}<div class="flash">{{.Flash}}</div>{{end}}
<div class="card">
  <h3 style="margin-top:0">افزودن نماینده (همکار فروش)</h3>
  <p class="muted">آدرس ورود نمایندگان: <a href="/reseller/login">/reseller/login</a></p>
  <form method="post" action="/resellers/create" class="form-grid">
    <input type="hidden" name="csrf" value="{{.CSRF}}">
    <div class="field"><label>عنوان نماینده</label><input name="title" required></div>
    <div class="field"><label>نام کاربری ورود</label><input name="username" required></div>
    <div class="field"><label>رمز عبور (حداقل ۸ کاراکتر)</label><input name="password" type="password" required></div>
    <div class="field"><label>آیدی تلگرام (اختیاری)</label><input name="telegram_id" type="number" value="0"></div>
    <div class="field"><label>درصد تخفیف همکار</label><input name="discount_percent" type="number" min="0" max="90" value="20"></div>
    <div class="field"><label>شارژ اولیه کیف پول (تومان)</label><input name="wallet_balance" type="number" min="0" value="0"></div>
    <div style="align-self:end"><button class="btn" type="submit">ایجاد نماینده</button></div>
  </form>
</div>
<table>
  <thead><tr><th>عنوان</th><th>نام کاربری</th><th>تخفیف</th><th>کیف پول (تومان)</th><th>وضعیت</th><th>عملیات</th></tr></thead>
  <tbody>
  {{range .Resellers}}
    <tr>
      <td>{{.Title}}</td><td>{{.Username}}</td><td>{{.DiscountPercent}}%</td><td>{{.WalletBalance}}</td>
      <td>{{if .Enabled}}<span class="badge badge-ok">فعال</span>{{else}}<span class="badge badge-bad">غیرفعال</span>{{end}}</td>
      <td><div class="actions">
        <form method="post" action="/resellers/topup" style="margin:0;display:flex;gap:4px">
          <input type="hidden" name="csrf" value="{{$.CSRF}}"><input type="hidden" name="id" value="{{.ID}}">
          <input name="amount" type="number" style="width:110px" placeholder="مبلغ شارژ">
          <button class="btn btn-ok btn-sm" type="submit">شارژ</button>
        </form>
        <form method="post" action="/resellers/toggle" style="margin:0"><input type="hidden" name="csrf" value="{{$.CSRF}}"><input type="hidden" name="id" value="{{.ID}}"><button class="btn btn-warn btn-sm" type="submit">تغییر وضعیت</button></form>
      </div></td>
    </tr>
  {{else}}<tr><td colspan="6" class="muted">نماینده‌ای ثبت نشده است.</td></tr>{{end}}
  </tbody>
</table>
{{template "foot" .}}{{end}}

{{define "support"}}{{template "head" .}}
{{if .Flash}}<div class="flash">{{.Flash}}</div>{{end}}
{{if .Selected}}
<div class="card">
  <h3 style="margin-top:0">تیکت #{{.Selected.ID}} — کاربر {{.Selected.TelegramID}} ({{.Selected.Status}})</h3>
  {{range .Messages}}
    <div style="padding:8px 12px;margin-bottom:8px;border-radius:8px;background:{{if eq .SenderRole "admin"}}#0ea5e922{{else}}#0f172a{{end}}">
      <div class="muted">{{.SenderRole}} • {{.CreatedAt}}</div>
      <div>{{.Message}}</div>
    </div>
  {{end}}
  <form method="post" action="/support/reply" style="margin-top:12px">
    <input type="hidden" name="csrf" value="{{.CSRF}}"><input type="hidden" name="id" value="{{.Selected.ID}}">
    <div class="field"><label>پاسخ ادمین (ارسال مستقیم به تلگرام کاربر)</label><textarea name="message" rows="3" required></textarea></div>
    <div style="margin-top:10px;display:flex;gap:8px">
      <button class="btn" type="submit">ارسال پاسخ</button>
    </div>
  </form>
</div>
{{end}}
<table>
  <thead><tr><th>#</th><th>کاربر</th><th>موضوع</th><th>وضعیت</th><th>آخرین بروزرسانی</th><th>عملیات</th></tr></thead>
  <tbody>
  {{range .Tickets}}
    <tr>
      <td>{{.ID}}</td><td>{{.TelegramID}}</td><td>{{.Subject}}</td><td><span class="badge">{{.Status}}</span></td><td>{{.UpdatedAt}}</td>
      <td><div class="actions">
        <a class="btn btn-sm" href="/support?id={{.ID}}">مشاهده و پاسخ</a>
        <form method="post" action="/support/close" style="margin:0"><input type="hidden" name="csrf" value="{{$.CSRF}}"><input type="hidden" name="id" value="{{.ID}}"><button class="btn btn-bad btn-sm" type="submit">بستن</button></form>
      </div></td>
    </tr>
  {{else}}<tr><td colspan="6" class="muted">تیکتی ثبت نشده است.</td></tr>{{end}}
  </tbody>
</table>
{{template "foot" .}}{{end}}

{{define "staff"}}{{template "head" .}}
{{if .Flash}}<div class="flash">{{.Flash}}</div>{{end}}
<div class="card">
  <h3 style="margin-top:0">پشتیبان‌گیری از دیتابیس</h3>
  <p class="muted">بکاپ خودکار روزانه در مسیر backups ذخیره می‌شود. برای دریافت فایل بکاپ لحظه‌ای کلیک کنید:</p>
  <a class="btn btn-ok" href="/backups/download">📥 دانلود بکاپ کامل SQLite</a>
</div>
<div class="card">
  <h3 style="margin-top:0">افزودن کارمند / ادمین فرعی (RBAC)</h3>
  <form method="post" action="/staff/create" class="form-grid">
    <input type="hidden" name="csrf" value="{{.CSRF}}">
    <div class="field"><label>نام کاربری</label><input name="username" required></div>
    <div class="field"><label>رمز عبور (حداقل ۸ کاراکتر)</label><input name="password" type="password" required></div>
    <div class="field">
      <label>دسترسی‌ها</label>
      <div style="display:flex;flex-wrap:wrap;gap:8px">
        <label class="check-row"><input type="checkbox" name="perms" value="orders" checked> سفارش‌ها</label>
        <label class="check-row"><input type="checkbox" name="perms" value="accounts" checked> اکانت‌ها</label>
        <label class="check-row"><input type="checkbox" name="perms" value="support" checked> پشتیبانی</label>
        <label class="check-row"><input type="checkbox" name="perms" value="plans"> پلن‌ها</label>
        <label class="check-row"><input type="checkbox" name="perms" value="users"> کاربران</label>
        <label class="check-row"><input type="checkbox" name="perms" value="resellers"> نمایندگان</label>
        <label class="check-row"><input type="checkbox" name="perms" value="settings"> تنظیمات</label>
      </div>
    </div>
    <div style="align-self:end"><button class="btn" type="submit">ایجاد کارمند</button></div>
  </form>
</div>
<table>
  <thead><tr><th>نام کاربری</th><th>دسترسی‌ها</th><th>تاریخ ایجاد</th><th>عملیات</th></tr></thead>
  <tbody>
  {{range .Staff}}
    <tr>
      <td>{{.Username}}</td><td>{{.Permissions}}</td><td>{{.CreatedAt}}</td>
      <td><form method="post" action="/staff/delete" style="margin:0"><input type="hidden" name="csrf" value="{{$.CSRF}}"><input type="hidden" name="id" value="{{.ID}}"><button class="btn btn-bad btn-sm" type="submit">حذف</button></form></td>
    </tr>
  {{else}}<tr><td colspan="4" class="muted">کارمندی ثبت نشده است.</td></tr>{{end}}
  </tbody>
</table>
{{template "foot" .}}{{end}}

{{define "customer_portal"}}<!doctype html>
<html lang="fa" dir="rtl"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>پورتال اشتراک‌های من</title>
<style>body{margin:0;padding:24px;background:#0f172a;color:#e2e8f0;font-family:tahoma,sans-serif}.card{max-width:800px;margin:0 auto 16px;background:#1e293b;border:1px solid #334155;border-radius:12px;padding:16px}pre{white-space:pre-wrap;word-break:break-all;background:#0f172a;padding:10px;border-radius:8px;font-size:12px}</style>
</head><body>
<h2 style="text-align:center">اشتراک‌های فعال شما (کاربر {{.TelegramID}})</h2>
{{range .Rows}}
<div class="card">
  <strong>{{upper .Account.Protocol}} — {{.Account.Username}}</strong>
  <div>حجم: {{fmtVol .Account.VolumeGB}} | مصرف: {{.UsageGB}} | انقضا: {{fmtTime .Account.ExpiryMS}}</div>
  {{if .Link}}<pre>{{.Link}}</pre>{{end}}
</div>
{{else}}<p style="text-align:center">هیچ اشتراکی یافت نشد.</p>{{end}}
</body></html>{{end}}

{{define "reseller_login"}}<!doctype html>
<html lang="fa" dir="rtl"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>ورود همکاران فروش</title>
<style>body{margin:0;min-height:100vh;display:flex;align-items:center;justify-content:center;background:#0f172a;color:#e2e8f0;font-family:tahoma,sans-serif}.box{width:100%;max-width:380px;background:#1e293b;border:1px solid #334155;border-radius:14px;padding:24px}input{width:100%;margin:6px 0 14px;padding:10px;border-radius:8px;border:1px solid #334155;background:#0f172a;color:#fff;box-sizing:border-box}button{width:100%;padding:10px;border:0;border-radius:8px;background:#0284c7;color:#fff;cursor:pointer}</style>
</head><body>
<form class="box" method="post" action="/reseller/login">
  <h3 style="margin-top:0">ورود به پنل نمایندگان</h3>
  {{if .Error}}<div style="color:#ef4444;margin-bottom:10px">{{.Error}}</div>{{end}}
  <label>نام کاربری</label><input name="username" required>
  <label>رمز عبور</label><input name="password" type="password" required>
  <button type="submit">ورود</button>
</form></body></html>{{end}}

{{define "reseller_portal"}}<!doctype html>
<html lang="fa" dir="rtl"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>پنل نماینده — {{.Reseller.Title}}</title>
<style>body{margin:0;padding:24px;background:#0f172a;color:#e2e8f0;font-family:tahoma,sans-serif}.card{max-width:720px;margin:0 auto 16px;background:#1e293b;border:1px solid #334155;border-radius:12px;padding:18px}input,select{width:100%;margin:6px 0 12px;padding:10px;border-radius:8px;border:1px solid #334155;background:#0f172a;color:#fff;box-sizing:border-box}button{padding:10px 16px;border:0;border-radius:8px;background:#0284c7;color:#fff;cursor:pointer}pre{white-space:pre-wrap;word-break:break-all;background:#0f172a;padding:10px;border-radius:8px}</style>
</head><body>
<div class="card">
  <h3 style="margin-top:0">پنل همکار فروش: {{.Reseller.Title}}</h3>
  <div>موجودی کیف پول: <strong>{{.Reseller.WalletBalance}} تومان</strong> | تخفیف همکار: <strong>{{.Reseller.DiscountPercent}}%</strong></div>
</div>
{{if .Flash}}<div class="card" style="border-color:#38bdf8">{{.Flash}}</div>{{end}}
{{if .CreatedLink}}<div class="card"><pre>{{.CreatedLink}}</pre></div>{{end}}
<div class="card">
  <h4 style="margin-top:0">ساخت اکانت جدید</h4>
  <form method="post" action="/reseller">
    <label>انتخاب پلن</label>
    <select name="plan_id">
      {{range .Plans}}<option value="{{.ID}}">{{.Title}} — {{.Price}} تومان ({{.DurationDays}} روز)</option>{{end}}
    </select>
    <label>نام کاربری اکانت (انگلیسی)</label>
    <input name="username" required>
    <button type="submit">ساخت آنی اکانت</button>
  </form>
</div>
</body></html>{{end}}
`
