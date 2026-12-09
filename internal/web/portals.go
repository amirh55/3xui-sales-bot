package web

import (
	"bytes"
	"encoding/csv"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/amirh55/3xui-sales-bot/internal/gateways"
	"github.com/amirh55/3xui-sales-bot/internal/security"
	"github.com/amirh55/3xui-sales-bot/internal/service"
	"github.com/amirh55/3xui-sales-bot/internal/store"
	"github.com/amirh55/3xui-sales-bot/internal/xui"
)

// --- Dynamic Services ---

func (s *Server) handleDynamicCreate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Redirect(w, r, "/plans", http.StatusSeeOther)
		return
	}
	title := strings.TrimSpace(r.FormValue("title"))
	days, _ := strconv.Atoi(r.FormValue("duration_days"))
	priceGB, _ := strconv.ParseInt(r.FormValue("price_per_gb"), 10, 64)
	priceUSDGB, _ := strconv.ParseFloat(r.FormValue("price_usd_per_gb"), 64)
	minGB, _ := strconv.Atoi(r.FormValue("min_gb"))
	maxGB, _ := strconv.Atoi(r.FormValue("max_gb"))
	limitIP, _ := strconv.Atoi(r.FormValue("limit_ip"))
	inboundID, _ := strconv.Atoi(r.FormValue("inbound_id"))

	liveList, _ := s.fetchLiveInbounds(r.Context())
	proto := ""
	for _, inb := range liveList {
		if inb.ID == inboundID {
			proto = strings.ToLower(inb.Protocol)
			break
		}
	}
	if !service.IsSupportedProtocol(proto) || title == "" {
		http.Redirect(w, r, "/plans?msg=اطلاعات+سرویس+حجمی+نامعتبر+است", http.StatusSeeOther)
		return
	}
	if err := s.store.CreateDynamicService(r.Context(), store.DynamicService{
		Title:         title,
		Protocol:      proto,
		InboundID:     inboundID,
		DurationDays:  days,
		PricePerGB:    priceGB,
		PriceUSDPerGB: priceUSDGB,
		MinGB:         minGB,
		MaxGB:         maxGB,
		LimitIP:       limitIP,
	}); err != nil {
		http.Redirect(w, r, "/plans?msg=خطا+در+ثبت+سرویس+حجمی", http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/plans?msg=سرویس+حجمی+اضافه+شد", http.StatusSeeOther)
}

func (s *Server) handleDynamicDelete(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		id, _ := strconv.ParseInt(r.FormValue("id"), 10, 64)
		_ = s.store.DeleteDynamicService(r.Context(), id)
	}
	http.Redirect(w, r, "/plans?msg=سرویس+حجمی+حذف+شد", http.StatusSeeOther)
}

// --- Discounts ---

func (s *Server) handleDiscounts(w http.ResponseWriter, r *http.Request) {
	items, _ := s.store.ListDiscounts(r.Context())
	s.renderPage(w, r, "discounts", map[string]any{
		"Discounts": items,
		"Flash":     r.URL.Query().Get("msg"),
	})
}

func (s *Server) handleDiscountCreate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Redirect(w, r, "/discounts", http.StatusSeeOther)
		return
	}
	pct, _ := strconv.Atoi(r.FormValue("percent"))
	maxUses, _ := strconv.Atoi(r.FormValue("max_uses"))
	err := s.store.CreateDiscount(r.Context(), store.DiscountCode{
		Code:      r.FormValue("code"),
		Percent:   pct,
		MaxUses:   maxUses,
		ExpiresAt: r.FormValue("expires_at"),
	})
	if err != nil {
		http.Redirect(w, r, "/discounts?msg=خطا+در+ثبت+کد+تخفیف", http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/discounts?msg=کد+تخفیف+ثبت+شد", http.StatusSeeOther)
}

func (s *Server) handleDiscountToggle(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		id, _ := strconv.ParseInt(r.FormValue("id"), 10, 64)
		_ = s.store.ToggleDiscount(r.Context(), id)
	}
	http.Redirect(w, r, "/discounts", http.StatusSeeOther)
}

func (s *Server) handleDiscountDelete(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		id, _ := strconv.ParseInt(r.FormValue("id"), 10, 64)
		_ = s.store.DeleteDiscount(r.Context(), id)
	}
	http.Redirect(w, r, "/discounts?msg=کد+تخفیف+حذف+شد", http.StatusSeeOther)
}

// --- Resellers Admin ---

func (s *Server) handleResellersAdmin(w http.ResponseWriter, r *http.Request) {
	list, _ := s.store.ListResellers(r.Context())
	s.renderPage(w, r, "resellers", map[string]any{
		"Resellers": list,
		"Flash":     r.URL.Query().Get("msg"),
	})
}

func (s *Server) handleResellerCreate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Redirect(w, r, "/resellers", http.StatusSeeOther)
		return
	}
	tgID, _ := strconv.ParseInt(r.FormValue("telegram_id"), 10, 64)
	bal, _ := strconv.ParseInt(r.FormValue("wallet_balance"), 10, 64)
	disc, _ := strconv.Atoi(r.FormValue("discount_percent"))
	hash, err := security.HashPassword(r.FormValue("password"))
	if err != nil {
		http.Redirect(w, r, "/resellers?msg=رمز+عبور+حداقل+۸+کاراکتر+باشد", http.StatusSeeOther)
		return
	}
	if err := s.store.CreateReseller(r.Context(), store.Reseller{
		TelegramID:      tgID,
		Username:        r.FormValue("username"),
		PasswordHash:    hash,
		Title:           strings.TrimSpace(r.FormValue("title")),
		WalletBalance:   bal,
		DiscountPercent: disc,
	}); err != nil {
		http.Redirect(w, r, "/resellers?msg=خطا+در+ثبت+نماینده", http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/resellers?msg=نماینده+ایجاد+شد", http.StatusSeeOther)
}

func (s *Server) handleResellerTopup(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		id, _ := strconv.ParseInt(r.FormValue("id"), 10, 64)
		amt, _ := strconv.ParseInt(r.FormValue("amount"), 10, 64)
		if amt != 0 {
			_ = s.store.TopupResellerWallet(r.Context(), id, amt)
		}
	}
	http.Redirect(w, r, "/resellers?msg=موجودی+به‌روزرسانی+شد", http.StatusSeeOther)
}

func (s *Server) handleResellerToggle(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		id, _ := strconv.ParseInt(r.FormValue("id"), 10, 64)
		_ = s.store.ToggleReseller(r.Context(), id)
	}
	http.Redirect(w, r, "/resellers", http.StatusSeeOther)
}

// --- Support Tickets & Macros ---

func (s *Server) handleSupport(w http.ResponseWriter, r *http.Request) {
	tickets, _ := s.store.ListSupportTickets(r.Context())
	macros, _ := s.store.ListSupportMacros(r.Context())
	var selected *store.SupportTicket
	var msgs []store.SupportMessage
	if tid, err := strconv.ParseInt(r.URL.Query().Get("id"), 10, 64); err == nil && tid > 0 {
		selected, msgs, _ = s.store.GetSupportTicket(r.Context(), tid)
	}
	s.renderPage(w, r, "support", map[string]any{
		"Tickets":  tickets,
		"Macros":   macros,
		"Selected": selected,
		"Messages": msgs,
		"Flash":    r.URL.Query().Get("msg"),
	})
}

func (s *Server) handleSupportReply(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Redirect(w, r, "/support", http.StatusSeeOther)
		return
	}
	tid, _ := strconv.ParseInt(r.FormValue("id"), 10, 64)
	msg := strings.TrimSpace(r.FormValue("message"))
	if tid > 0 && msg != "" {
		if t, _, err := s.store.GetSupportTicket(r.Context(), tid); err == nil {
			_ = s.store.AddSupportMessage(r.Context(), tid, "admin", msg)
			if s.notifier != nil {
				s.notifier.NotifyUser(t.TelegramID, fmt.Sprintf("📩 پاسخ پشتیبانی به تیکت #%d:\n%s", tid, msg))
			}
		}
	}
	http.Redirect(w, r, fmt.Sprintf("/support?id=%d&msg=پاسخ+ارسال+شد", tid), http.StatusSeeOther)
}

func (s *Server) handleSupportClose(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		tid, _ := strconv.ParseInt(r.FormValue("id"), 10, 64)
		_ = s.store.CloseSupportTicket(r.Context(), tid)
	}
	http.Redirect(w, r, "/support?msg=تیکت+بسته+شد", http.StatusSeeOther)
}

func (s *Server) handleMacroCreate(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		_ = s.store.CreateSupportMacro(r.Context(), strings.TrimSpace(r.FormValue("title")), strings.TrimSpace(r.FormValue("body")))
	}
	http.Redirect(w, r, "/support?msg=ماکرو+ذخیره+شد", http.StatusSeeOther)
}

// --- Staff & Backups & CSV Export ---

func (s *Server) handleStaff(w http.ResponseWriter, r *http.Request) {
	staff, _ := s.store.ListStaffAdmins(r.Context())
	s.renderPage(w, r, "staff", map[string]any{
		"Staff": staff,
		"Flash": r.URL.Query().Get("msg"),
	})
}

func (s *Server) handleStaffCreate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Redirect(w, r, "/staff", http.StatusSeeOther)
		return
	}
	hash, err := security.HashPassword(r.FormValue("password"))
	if err != nil {
		http.Redirect(w, r, "/staff?msg=رمز+عبور+حداقل+۸+کاراکتر+باشد", http.StatusSeeOther)
		return
	}
	perms := strings.Join(r.Form["perms"], ",")
	if perms == "" {
		perms = "orders,accounts,support"
	}
	if err := s.store.CreateStaffAdmin(r.Context(), store.StaffAdmin{
		Username:     r.FormValue("username"),
		PasswordHash: hash,
		Permissions:  perms,
	}); err != nil {
		http.Redirect(w, r, "/staff?msg=خطا+در+ایجاد+کارمند", http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/staff?msg=کارمند+اضافه+شد", http.StatusSeeOther)
}

func (s *Server) handleStaffDelete(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		id, _ := strconv.ParseInt(r.FormValue("id"), 10, 64)
		_ = s.store.DeleteStaffAdmin(r.Context(), id)
	}
	http.Redirect(w, r, "/staff?msg=کارمند+حذف+شد", http.StatusSeeOther)
}

func (s *Server) handleBackupDownload(w http.ResponseWriter, r *http.Request) {
	tmp := filepath.Join(os.TempDir(), fmt.Sprintf("3xui-backup-%d.sqlite3", time.Now().UnixNano()))
	defer os.Remove(tmp)
	if err := s.store.BackupSnapshot(r.Context(), tmp); err != nil {
		http.Error(w, "Backup error: "+err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=\"3xui-bot-%s.sqlite3\"", time.Now().Format("20060102")))
	http.ServeFile(w, r, tmp)
}

func (s *Server) handleReportCSV(w http.ResponseWriter, r *http.Request) {
	orders, _ := s.store.ListAllOrders(r.Context(), 1000)
	var buf bytes.Buffer
	buf.Write([]byte{0xEF, 0xBB, 0xBF}) // UTF-8 BOM for Excel Persian compatibility
	cw := csv.NewWriter(&buf)
	_ = cw.Write([]string{"ID", "TelegramID", "Username", "Protocol", "VolumeGB", "Days", "PriceToman", "PriceUSD", "Status", "CreatedAt"})
	for _, o := range orders {
		_ = cw.Write([]string{
			strconv.FormatInt(o.ID, 10),
			strconv.FormatInt(o.TelegramID, 10),
			o.Username,
			o.Protocol,
			strconv.Itoa(o.VolumeGB),
			strconv.Itoa(o.DurationDays),
			strconv.FormatInt(o.Price, 10),
			fmt.Sprintf("%.2f", o.PriceUSD),
			o.Status,
			o.CreatedAt,
		})
	}
	cw.Flush()
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=\"orders-%s.csv\"", time.Now().Format("20060102")))
	_, _ = w.Write(buf.Bytes())
}

// --- Payment Gateway Callback (ZarinPal / Zibal) ---

func (s *Server) handleGatewayCallback(w http.ResponseWriter, r *http.Request) {
	provider := strings.TrimPrefix(r.URL.Path, "/payments/callback/")
	token := strings.TrimSpace(r.URL.Query().Get("token"))
	if token == "" {
		http.Error(w, "Missing token", http.StatusBadRequest)
		return
	}
	gp, err := s.store.GetGatewayPaymentByToken(r.Context(), token)
	if err != nil {
		http.Error(w, "Payment not found", http.StatusNotFound)
		return
	}
	if gp.Status == "paid" {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, `<html dir="rtl"><body style="font-family:tahoma;text-align:center;padding:40px"><h2>✅ پرداخت قبلاً تأیید شده است</h2></body></html>`)
		return
	}

	gwCfg, err := s.store.GetGatewayConfig(r.Context(), provider)
	if err != nil {
		http.Error(w, "Gateway config missing", http.StatusBadRequest)
		return
	}

	authority := gp.Authority
	if a := r.URL.Query().Get("Authority"); a != "" {
		authority = a
	}
	if t := r.URL.Query().Get("trackId"); t != "" {
		authority = t
	}

	ver, err := gateways.VerifyPayment(r.Context(), provider, gwCfg.MerchantID, gwCfg.Sandbox, gp.AmountToman, authority)
	if err != nil || !ver.Success {
		_ = s.store.CompleteGatewayPayment(r.Context(), token, "failed", "")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, `<html dir="rtl"><body style="font-family:tahoma;text-align:center;padding:40px"><h2>❌ پرداخت ناموفق یا لغو شد</h2></body></html>`)
		return
	}

	_ = s.store.CompleteGatewayPayment(r.Context(), token, "paid", ver.RefID)
	_ = s.store.SetOrderStatus(r.Context(), gp.OrderID, "review")
	o, err := s.store.GetOrder(r.Context(), gp.OrderID)
	if err == nil {
		days := o.DurationDays
		if days <= 0 {
			days = o.Months * 30
		}
		if o.RenewalAccountID > 0 {
			if acc, err := s.store.GetAccount(r.Context(), o.RenewalAccountID); err == nil {
				if newExp, err := service.RenewPanelAccount(r.Context(), s.panel, acc.InboundID, acc.Protocol, acc.PanelIdentity, acc.ExpiryMS, days, o.VolumeGB); err == nil {
					_ = s.store.UpdateAccountExpiryAndVolume(r.Context(), acc.ID, newExp, o.VolumeGB)
					_ = s.store.SetOrderStatus(r.Context(), o.ID, "paid")
					if s.notifier != nil {
						s.notifier.NotifyUser(o.TelegramID, fmt.Sprintf("✅ پرداخت آنلاین موفق (کد پیگیری: %s)!\nاشتراک %s تمدید شد.", ver.RefID, acc.Username))
					}
				}
			}
		} else {
			if created, err := service.CreatePanelAccountWithOptions(r.Context(), s.panel, o.Protocol, o.InboundID, o.Username, o.TelegramID, o.VolumeGB, days, o.LimitIP, false); err == nil {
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
						effCfg := s.effectiveConfig(r.Context())
						if txt, err := service.RenderConnection(effCfg, o.Protocol, inb, created.Email, created.Credential, created.Identity, created.SubID); err == nil {
							s.notifier.NotifyUser(o.TelegramID, fmt.Sprintf("✅ پرداخت آنلاین موفق (کد پیگیری: %s)!\n\n%s", ver.RefID, txt))
						}
					}
				}
			}
		}
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	fmt.Fprintf(w, `<html dir="rtl"><body style="font-family:tahoma;text-align:center;padding:40px;background:#0f172a;color:#e2e8f0"><h2>✅ پرداخت با موفقیت انجام شد</h2><p>کد پیگیری: %s</p><p>لینک اتصال به تلگرام شما ارسال شد.</p></body></html>`, ver.RefID)
}

// --- Customer Portal (/portal/<token>) ---

func (s *Server) handleCustomerPortal(w http.ResponseWriter, r *http.Request) {
	token := strings.TrimSpace(strings.TrimPrefix(r.URL.Path, "/portal/"))
	uid, err := s.store.ValidatePortalToken(r.Context(), token)
	if err != nil {
		http.Error(w, "لینک نامعتبر یا منقضی شده است.", http.StatusForbidden)
		return
	}
	accs, _ := s.store.ListUserAccounts(r.Context(), uid)
	effCfg := s.effectiveConfig(r.Context())
	type portalRow struct {
		Account store.Account
		UsageGB string
		Link    string
	}
	var rows []portalRow
	for _, a := range accs {
		usage := "نامشخص"
		if s.panel != nil {
			if tr, err := s.panel.GetClientTraffic(r.Context(), a.PanelIdentity, a.Username); err == nil {
				usage = fmt.Sprintf("%.2f GB", float64(tr.Up+tr.Down)/(1024*1024*1024))
			}
		}
		link := ""
		if s.panel != nil {
			if inb, err := s.panel.GetInbound(r.Context(), a.InboundID); err == nil {
				link, _ = service.RenderConnection(effCfg, a.Protocol, inb, a.Username, a.Credential, a.PanelIdentity, a.SubID)
			}
		}
		rows = append(rows, portalRow{Account: a, UsageGB: usage, Link: link})
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = s.tpl.ExecuteTemplate(w, "customer_portal", map[string]any{
		"TelegramID": uid,
		"Rows":       rows,
	})
}

// --- Reseller Portal (/reseller) ---

func (s *Server) handleResellerLogin(w http.ResponseWriter, r *http.Request) {
	errMsg := ""
	if r.Method == http.MethodPost {
		_ = r.ParseForm()
		user := strings.TrimSpace(r.FormValue("username"))
		pass := r.FormValue("password")
		res, err := s.store.GetResellerByUsername(r.Context(), user)
		if err == nil && res.Enabled && security.VerifyPassword(pass, res.PasswordHash) {
			exp := time.Now().Add(24 * time.Hour).Unix()
			val := fmt.Sprintf("reseller:%s|%d", res.Username, exp)
			http.SetCookie(w, &http.Cookie{
				Name:     "xui_reseller_session",
				Value:    s.sign(val),
				Path:     "/reseller",
				HttpOnly: true,
				Secure:   s.cfg.WebCookieSecure,
				SameSite: http.SameSiteLaxMode,
				MaxAge:   86400,
			})
			http.Redirect(w, r, "/reseller", http.StatusSeeOther)
			return
		}
		errMsg = "نام کاربری یا رمز عبور اشتباه است."
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = s.tpl.ExecuteTemplate(w, "reseller_login", map[string]any{"Error": errMsg})
}

func (s *Server) handleResellerPortal(w http.ResponseWriter, r *http.Request) {
	c, err := r.Cookie("xui_reseller_session")
	if err != nil {
		http.Redirect(w, r, "/reseller/login", http.StatusSeeOther)
		return
	}
	val, ok := s.verify(c.Value)
	if !ok || !strings.HasPrefix(val, "reseller:") {
		http.Redirect(w, r, "/reseller/login", http.StatusSeeOther)
		return
	}
	parts := strings.SplitN(strings.TrimPrefix(val, "reseller:"), "|", 2)
	if len(parts) != 2 {
		http.Redirect(w, r, "/reseller/login", http.StatusSeeOther)
		return
	}
	res, err := s.store.GetResellerByUsername(r.Context(), parts[0])
	if err != nil || !res.Enabled {
		http.Redirect(w, r, "/reseller/login", http.StatusSeeOther)
		return
	}

	flash := ""
	createdLink := ""
	if r.Method == http.MethodPost {
		_ = r.ParseForm()
		pid, _ := strconv.ParseInt(r.FormValue("plan_id"), 10, 64)
		uname := strings.TrimSpace(r.FormValue("username"))
		plan, err := s.store.GetPlan(r.Context(), pid)
		if err != nil || !plan.Enabled || uname == "" {
			flash = "پلن یا نام کاربری نامعتبر است."
		} else {
			cost := plan.Price * int64(100-res.DiscountPercent) / 100
			if err := s.store.DebitResellerWallet(r.Context(), res.ID, cost); err != nil {
				flash = err.Error()
			} else {
				days := plan.DurationDays
				if days <= 0 {
					days = plan.Months * 30
				}
				created, err := service.CreatePanelAccountWithOptions(r.Context(), s.panel, plan.Protocol, plan.InboundID, uname, res.TelegramID+1, plan.VolumeGB, days, plan.LimitIP, false)
				if err != nil {
					_ = s.store.TopupResellerWallet(r.Context(), res.ID, cost)
					flash = "خطا در ساخت اکانت در پنل: " + err.Error()
				} else {
					_, _ = s.store.CreateAccount(r.Context(), store.Account{
						TelegramID:    res.TelegramID,
						OrderID:       0,
						InboundID:     plan.InboundID,
						Protocol:      plan.Protocol,
						Username:      created.Email,
						PanelIdentity: created.Identity,
						Credential:    created.Credential,
						SubID:         created.SubID,
						VolumeGB:      plan.VolumeGB,
						ExpiryMS:      created.ExpiryMS,
					})
					if inb, err := s.panel.GetInbound(r.Context(), plan.InboundID); err == nil {
						createdLink, _ = service.RenderConnection(s.effectiveConfig(r.Context()), plan.Protocol, inb, created.Email, created.Credential, created.Identity, created.SubID)
					}
					flash = fmt.Sprintf("اکانت %s با هزینه %d تومان ساخته شد.", uname, cost)
					res.WalletBalance -= cost
				}
			}
		}
	}

	plans, _ := s.store.ListPlans(r.Context(), true)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = s.tpl.ExecuteTemplate(w, "reseller_portal", map[string]any{
		"Reseller":    res,
		"Plans":       plans,
		"Flash":       flash,
		"CreatedLink": createdLink,
	})
}

// Helper for dynamic inbound protocol check
func findInboundProtocol(inbounds []xui.Inbound, id int) string {
	for _, inb := range inbounds {
		if inb.ID == id {
			return strings.ToLower(inb.Protocol)
		}
	}
	return ""
}
