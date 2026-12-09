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
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/amirh55/3xui-sales-bot/internal/config"
	"github.com/amirh55/3xui-sales-bot/internal/service"
	"github.com/amirh55/3xui-sales-bot/internal/store"
	"github.com/amirh55/3xui-sales-bot/internal/xui"
)

type Notifier interface {
	NotifyUser(chatID int64, text string)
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
	mux.HandleFunc("/", s.requireAuth(s.handleDashboard))
	mux.HandleFunc("/orders", s.requireAuth(s.handleOrders))
	mux.HandleFunc("/orders/approve", s.requireAuth(s.handleOrderApprove))
	mux.HandleFunc("/orders/reject", s.requireAuth(s.handleOrderReject))
	mux.HandleFunc("/accounts", s.requireAuth(s.handleAccounts))
	mux.HandleFunc("/accounts/delete", s.requireAuth(s.handleAccountDelete))
	mux.HandleFunc("/plans", s.requireAuth(s.handlePlans))
	mux.HandleFunc("/plans/create", s.requireAuth(s.handlePlanCreate))
	mux.HandleFunc("/plans/toggle", s.requireAuth(s.handlePlanToggle))
	mux.HandleFunc("/plans/delete", s.requireAuth(s.handlePlanDelete))
	mux.HandleFunc("/users", s.requireAuth(s.handleUsers))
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
		if uOK && pOK {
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

func (s *Server) handleDashboard(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	stats, _ := s.store.GetStats(r.Context())
	var inbounds []xui.Inbound
	var panelErr string
	if s.panel != nil {
		ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
		defer cancel()
		list, err := s.panel.ListInbounds(ctx)
		if err != nil {
			panelErr = err.Error()
		} else {
			inbounds = list
		}
	}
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
	if err != nil || (o.Status != "review" && o.Status != "awaiting_receipt") {
		http.Redirect(w, r, "/orders?msg=سفارش+قابل+تأیید+نیست", http.StatusSeeOther)
		return
	}

	days := o.DurationDays
	if days <= 0 {
		days = o.Months * 30
	}
	if o.RenewalAccountID > 0 {
		acc, err := s.store.GetAccount(r.Context(), o.RenewalAccountID)
		if err != nil {
			http.Redirect(w, r, "/orders?msg=اکانت+مبدا+یافت+نشد", http.StatusSeeOther)
			return
		}
		newExp, err := service.RenewPanelAccount(r.Context(), s.panel, acc.InboundID, acc.Protocol, acc.PanelIdentity, acc.ExpiryMS, days, o.VolumeGB)
		if err != nil {
			http.Redirect(w, r, "/orders?msg=خطا+در+تمدید+پنل", http.StatusSeeOther)
			return
		}
		_ = s.store.UpdateAccountExpiryAndVolume(r.Context(), acc.ID, newExp, o.VolumeGB)
		_ = s.store.SetOrderStatus(r.Context(), o.ID, "paid")
		if s.notifier != nil {
			s.notifier.NotifyUser(o.TelegramID, fmt.Sprintf("✅ اشتراک %s شما با موفقیت تمدید شد.", acc.Username))
		}
		http.Redirect(w, r, "/orders?msg=تمدید+انجام+شد", http.StatusSeeOther)
		return
	}

	created, err := service.CreatePanelAccountWithOptions(r.Context(), s.panel, o.Protocol, o.InboundID, o.Username, o.TelegramID, o.VolumeGB, days, o.LimitIP, false)
	if err != nil {
		_ = s.store.SetOrderStatus(r.Context(), o.ID, "failed")
		http.Redirect(w, r, "/orders?msg=خطا+در+ساخت+اکانت+پنل", http.StatusSeeOther)
		return
	}
	_, _ = s.store.CreateAccount(r.Context(), store.Account{
		TelegramID:    o.TelegramID,
		OrderID:       o.ID,
		InboundID:     o.InboundID,
		Protocol:      o.Protocol,
		Username:      created.Email,
		PanelIdentity: created.Identity,
		Credential:    created.Credential,
		SubID:         created.SubID,
		VolumeGB:      o.VolumeGB,
		ExpiryMS:      created.ExpiryMS,
	})
	_ = s.store.SetOrderStatus(r.Context(), o.ID, "paid")

	if s.notifier != nil {
		if inb, err := s.panel.GetInbound(r.Context(), o.InboundID); err == nil {
			if txt, err := service.RenderConnection(s.cfg, o.Protocol, inb, created.Email, created.Credential, created.Identity, created.SubID); err == nil {
				s.notifier.NotifyUser(o.TelegramID, "✅ پرداخت شما تأیید شد و اشتراک آماده است:\n\n"+txt)
			}
		}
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
			_ = s.panel.DeleteClient(r.Context(), acc.InboundID, acc.PanelIdentity)
		}
		_ = s.store.DeleteAccount(r.Context(), aid)
	}
	http.Redirect(w, r, "/accounts?msg=اکانت+حذف+شد", http.StatusSeeOther)
}

func (s *Server) handlePlans(w http.ResponseWriter, r *http.Request) {
	plans, _ := s.store.ListPlans(r.Context(), false)
	s.renderPage(w, r, "plans", map[string]any{
		"Plans": plans,
		"Flash": r.URL.Query().Get("msg"),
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
	inboundID, _ := strconv.Atoi(r.FormValue("inbound_id"))
	protocol := strings.ToLower(strings.TrimSpace(r.FormValue("protocol")))
	if !service.IsSupportedProtocol(protocol) || inboundID <= 0 {
		http.Redirect(w, r, "/plans?msg=پروتکل+یا+شناسه+Inbound+نامعتبر+است", http.StatusSeeOther)
		return
	}
	_, err := s.store.CreatePlan(r.Context(), store.Plan{
		Code:         strings.TrimSpace(r.FormValue("code")),
		Title:        strings.TrimSpace(r.FormValue("title")),
		Protocol:     protocol,
		VolumeGB:     vol,
		DurationDays: days,
		LimitIP:      limitIP,
		Price:        price,
		PriceUSD:     priceUSD,
		InboundID:    inboundID,
	})
	if err != nil {
		http.Redirect(w, r, "/plans?msg=خطا+در+ثبت+پلن", http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/plans?msg=پلن+جدید+اضافه+شد", http.StatusSeeOther)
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

func (s *Server) handleUsers(w http.ResponseWriter, r *http.Request) {
	users, _ := s.store.ListUsers(r.Context(), 200)
	s.renderPage(w, r, "users", map[string]any{
		"Users": users,
	})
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
  .card{background:var(--card);border:1px solid var(--border);border-radius:12px;padding:16px}
  .stat-val{font-size:24px;font-weight:700;color:var(--accent);margin-top:6px}
  .muted{color:var(--muted);font-size:13px}
  table{width:100%;border-collapse:collapse;background:var(--card);border-radius:12px;overflow:hidden;border:1px solid var(--border)}
  th,td{padding:10px 12px;border-bottom:1px solid var(--border);text-align:right;font-size:13px}
  th{background:#0f172a88;color:var(--muted)}
  .btn{border:0;border-radius:8px;padding:6px 12px;cursor:pointer;font-family:inherit;font-size:13px;color:#fff;background:#0284c7}
  .btn-ok{background:var(--ok)} .btn-bad{background:var(--bad)} .btn-warn{background:var(--warn)}
  input,select{background:#0f172a;border:1px solid var(--border);color:var(--text);padding:8px 10px;border-radius:8px;font-family:inherit;font-size:13px}
  .flash{background:#0ea5e922;border:1px solid var(--accent);padding:10px 14px;border-radius:10px;margin-bottom:16px}
  .err{background:#ef444422;border:1px solid var(--bad);padding:10px 14px;border-radius:10px;margin-bottom:16px}
  .form-grid{display:grid;grid-template-columns:repeat(auto-fit,minmax(160px,1fr));gap:10px;margin-top:12px}
  .badge{display:inline-block;padding:2px 8px;border-radius:999px;font-size:12px;background:#334155}
  .badge-ok{background:#22c55e22;color:var(--ok)} .badge-bad{background:#ef444422;color:var(--bad)} .badge-warn{background:#f59e0b22;color:var(--warn)}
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
    <a href="/users" class="{{if eq .Active "users"}}active{{end}}">کاربران</a>
  </div>
  <form method="post" action="/logout" style="margin:0">
    <input type="hidden" name="csrf" value="{{.CSRF}}">
    <button class="btn btn-bad" type="submit">خروج</button>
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
  input{width:100%;margin:8px 0 14px;padding:10px;border-radius:8px;border:1px solid #334155;background:#0f172a;color:#fff;box-sizing:border-box}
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
<h3>سفارش‌ها</h3>
<table>
  <thead><tr><th>#</th><th>کاربر</th><th>نام کاربری</th><th>پروتکل</th><th>حجم / مدت</th><th>مبلغ (تومان)</th><th>وضعیت</th><th>عملیات</th></tr></thead>
  <tbody>
  {{range .Orders}}
    <tr>
      <td>{{.ID}}</td><td>{{.TelegramID}}</td><td>{{.Username}}</td><td>{{upper .Protocol}}</td>
      <td>{{fmtVol .VolumeGB}} / {{.DurationDays}} روز</td><td>{{.Price}}</td>
      <td><span class="badge">{{.Status}}</span></td>
      <td style="display:flex;gap:6px">
        {{if or (eq .Status "review") (eq .Status "awaiting_receipt")}}
        <form method="post" action="/orders/approve" style="margin:0">
          <input type="hidden" name="csrf" value="{{$.CSRF}}"><input type="hidden" name="id" value="{{.ID}}">
          <button class="btn btn-ok" type="submit">تأیید و ساخت</button>
        </form>
        <form method="post" action="/orders/reject" style="margin:0">
          <input type="hidden" name="csrf" value="{{$.CSRF}}"><input type="hidden" name="id" value="{{.ID}}">
          <button class="btn btn-bad" type="submit">رد</button>
        </form>
        {{end}}
      </td>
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
          <button class="btn btn-bad" type="submit">حذف</button>
        </form>
      </td>
    </tr>
  {{else}}<tr><td colspan="9" class="muted">اکانتی وجود ندارد.</td></tr>{{end}}
  </tbody>
</table>
{{template "foot" .}}{{end}}

{{define "plans"}}{{template "head" .}}
{{if .Flash}}<div class="flash">{{.Flash}}</div>{{end}}
<div class="card" style="margin-bottom:20px">
  <h4 style="margin:0">افزودن پلن جدید</h4>
  <form method="post" action="/plans/create" class="form-grid">
    <input type="hidden" name="csrf" value="{{.CSRF}}">
    <input name="code" placeholder="کد پلن (مثلاً plan-4)" required>
    <input name="title" placeholder="عنوان پلن" required>
    <select name="protocol"><option value="vless">VLESS</option><option value="vmess">VMess</option><option value="trojan">Trojan</option><option value="shadowsocks">Shadowsocks</option></select>
    <input name="volume_gb" type="number" value="0" placeholder="حجم GB (0=نامحدود)" required>
    <input name="duration_days" type="number" value="30" placeholder="مدت (روز)" required>
    <input name="limit_ip" type="number" value="2" placeholder="تعداد کاربر (IP)" required>
    <input name="price" type="number" placeholder="قیمت (تومان)" required>
    <input name="price_usd" type="number" step="0.01" value="0" placeholder="قیمت (دلار)">
    <input name="inbound_id" type="number" value="3" placeholder="Inbound ID" required>
    <button class="btn" type="submit">افزودن پلن</button>
  </form>
</div>
<table>
  <thead><tr><th>کد</th><th>عنوان</th><th>پروتکل</th><th>حجم / مدت</th><th>IP</th><th>تومان / دلار</th><th>Inbound</th><th>وضعیت</th><th>عملیات</th></tr></thead>
  <tbody>
  {{range .Plans}}
    <tr>
      <td>{{.Code}}</td><td>{{.Title}}</td><td>{{upper .Protocol}}</td>
      <td>{{fmtVol .VolumeGB}} / {{.DurationDays}} روز</td><td>{{.LimitIP}}</td>
      <td>{{.Price}} / ${{.PriceUSD}}</td><td>{{.InboundID}}</td>
      <td>{{if .Enabled}}<span class="badge badge-ok">فعال</span>{{else}}<span class="badge badge-bad">غیرفعال</span>{{end}}</td>
      <td style="display:flex;gap:6px">
        <form method="post" action="/plans/toggle" style="margin:0">
          <input type="hidden" name="csrf" value="{{$.CSRF}}"><input type="hidden" name="id" value="{{.ID}}">
          <button class="btn btn-warn" type="submit">تغییر وضعیت</button>
        </form>
        <form method="post" action="/plans/delete" style="margin:0">
          <input type="hidden" name="csrf" value="{{$.CSRF}}"><input type="hidden" name="id" value="{{.ID}}">
          <button class="btn btn-bad" type="submit">حذف</button>
        </form>
      </td>
    </tr>
  {{else}}<tr><td colspan="9" class="muted">پلنی ثبت نشده است.</td></tr>{{end}}
  </tbody>
</table>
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
`
