package bot

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/amirh55/3xui-sales-bot/internal/config"
	"github.com/amirh55/3xui-sales-bot/internal/gateways"
	"github.com/amirh55/3xui-sales-bot/internal/oxapay"
	"github.com/amirh55/3xui-sales-bot/internal/service"
	"github.com/amirh55/3xui-sales-bot/internal/store"
	"github.com/amirh55/3xui-sales-bot/internal/xui"
	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"
	qrcode "github.com/skip2/go-qrcode"
)

var usernameRe = regexp.MustCompile(`^[A-Za-z0-9_]{3,32}$`)

type userSession struct {
	step             string
	planID           int64
	dynamicServiceID int64
	customVolumeGB   int
	orderID          int64
	accountID        int64
}

type Bot struct {
	api    *tgbotapi.BotAPI
	cfg    *config.Config
	store  *store.Store
	panel  *xui.Client
	oxapay *oxapay.Client

	mu       sync.Mutex
	sessions map[int64]*userSession
}

func New(cfg *config.Config, st *store.Store, panel *xui.Client, oxa *oxapay.Client) (*Bot, error) {
	api, err := tgbotapi.NewBotAPI(cfg.BotToken)
	if err != nil {
		return nil, err
	}
	return &Bot{
		api:      api,
		cfg:      cfg,
		store:    st,
		panel:    panel,
		oxapay:   oxa,
		sessions: make(map[int64]*userSession),
	}, nil
}

func (b *Bot) Run(ctx context.Context) error {
	u := tgbotapi.NewUpdate(0)
	u.Timeout = 30
	updates := b.api.GetUpdatesChan(u)

	log.Printf("Telegram bot @%s started", b.api.Self.UserName)
	for {
		select {
		case <-ctx.Done():
			b.api.StopReceivingUpdates()
			return nil
		case upd, ok := <-updates:
			if !ok {
				return nil
			}
			go b.handleUpdate(ctx, upd)
		}
	}
}

func (b *Bot) getSession(uid int64) *userSession {
	b.mu.Lock()
	defer b.mu.Unlock()
	s, ok := b.sessions[uid]
	if !ok {
		s = &userSession{}
		b.sessions[uid] = s
	}
	return s
}

func (b *Bot) clearSession(uid int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.sessions, uid)
}

func (b *Bot) isAdmin(uid int64) bool {
	return b.cfg.AdminIDs[uid]
}

func (b *Bot) handleUpdate(ctx context.Context, upd tgbotapi.Update) {
	if upd.PreCheckoutQuery != nil {
		_, _ = b.api.Request(tgbotapi.PreCheckoutConfig{
			PreCheckoutQueryID: upd.PreCheckoutQuery.ID,
			OK:                 true,
		})
		return
	}
	if upd.CallbackQuery != nil {
		b.handleCallback(ctx, upd.CallbackQuery)
		return
	}
	if upd.Message == nil || upd.Message.From == nil {
		return
	}
	msg := upd.Message
	uid := msg.From.ID
	fullName := strings.TrimSpace(msg.From.FirstName + " " + msg.From.LastName)

	var refID int64
	if msg.IsCommand() && msg.Command() == "start" {
		if arg := strings.TrimSpace(msg.CommandArguments()); arg != "" {
			if parsed, err := strconv.ParseInt(strings.TrimPrefix(arg, "ref_"), 10, 64); err == nil {
				refID = parsed
			}
		}
	}
	_ = b.store.UpsertUserWithRef(ctx, uid, msg.From.UserName, fullName, refID)

	if msg.SuccessfulPayment != nil {
		b.handleStarsSuccess(ctx, uid, msg.SuccessfulPayment.InvoicePayload)
		return
	}

	if msg.IsCommand() {
		switch msg.Command() {
		case "start":
			b.clearSession(uid)
			firstName := strings.TrimSpace(msg.From.FirstName)
			if firstName == "" {
				firstName = "کاربر"
			}
			welcome := fmt.Sprintf("سلام %s عزیز!\nبه ربات Q2VPN خوش آمدید.\n\nاز منوی زیر گزینه مورد نظر خود را انتخاب کنید:", firstName)
			b.sendMainMenu(uid, welcome)
		case "admin":
			if !b.isAdmin(uid) {
				b.sendText(uid, "شما دسترسی مدیریت ندارید.")
				return
			}
			b.clearSession(uid)
			b.sendAdminMenu(uid)
		case "reply":
			if !b.isAdmin(uid) {
				return
			}
			parts := strings.SplitN(strings.TrimSpace(msg.CommandArguments()), " ", 2)
			if len(parts) != 2 {
				b.sendText(uid, "فرمت: /reply <ticket_id> <متن پاسخ>")
				return
			}
			tid, _ := strconv.ParseInt(parts[0], 10, 64)
			t, _, err := b.store.GetSupportTicket(ctx, tid)
			if err != nil {
				b.sendText(uid, "تیکت پیدا نشد.")
				return
			}
			_ = b.store.AddSupportMessage(ctx, tid, "admin", parts[1])
			b.sendText(t.TelegramID, fmt.Sprintf("📩 پاسخ پشتیبانی به تیکت #%d:\n%s", tid, parts[1]))
			b.sendText(uid, fmt.Sprintf("پاسخ برای تیکت #%d ارسال شد.", tid))
		default:
			b.sendMainMenu(uid, "دستور ناشناخته است. از منوی زیر استفاده کنید:")
		}
		return
	}

	b.handleStatefulMessage(ctx, msg)
}

func (b *Bot) sendMainMenu(chatID int64, text string) {
	rows := [][]tgbotapi.KeyboardButton{
		{
			tgbotapi.NewKeyboardButton("🛒 خرید سرویس"),
			tgbotapi.NewKeyboardButton("🎁 اکانت تست رایگان"),
		},
		{
			tgbotapi.NewKeyboardButton("📱 سرویس‌های من"),
			tgbotapi.NewKeyboardButton("👛 کیف پول و دعوت"),
		},
		{
			tgbotapi.NewKeyboardButton("🌐 پنل وب من"),
			tgbotapi.NewKeyboardButton("💬 پشتیبانی"),
		},
		{
			tgbotapi.NewKeyboardButton("📖 آموزش اتصال"),
		},
	}
	if b.isAdmin(chatID) {
		rows[3] = append(rows[3], tgbotapi.NewKeyboardButton("⚙️ پنل مدیریت"))
	}
	kb := tgbotapi.NewReplyKeyboard(rows...)
	kb.ResizeKeyboard = true
	m := tgbotapi.NewMessage(chatID, text)
	m.ReplyMarkup = kb
	_, _ = b.api.Send(m)
}

func (b *Bot) sendAdminMenu(chatID int64) {
	rows := [][]tgbotapi.InlineKeyboardButton{
		{
			tgbotapi.NewInlineKeyboardButtonData("🧾 سفارش‌های در انتظار", "admin:orders"),
			tgbotapi.NewInlineKeyboardButtonData("📊 آمار سیستم", "admin:stats"),
		},
		{
			tgbotapi.NewInlineKeyboardButtonData("📦 مدیریت پلن‌ها", "admin:plans"),
			tgbotapi.NewInlineKeyboardButtonData("🔌 Inboundهای 3x-ui", "admin:inbounds"),
		},
		{
			tgbotapi.NewInlineKeyboardButtonData("🧪 تنظیم Inbound تست", "admin:testinbound"),
			tgbotapi.NewInlineKeyboardButtonData("📢 پیام همگانی", "admin:broadcast"),
		},
		{
			tgbotapi.NewInlineKeyboardButtonData("🔙 منوی اصلی", "menu:main"),
		},
	}
	m := tgbotapi.NewMessage(chatID, "پنل مدیریت ربات 3x-ui:")
	m.ReplyMarkup = tgbotapi.NewInlineKeyboardMarkup(rows...)
	_, _ = b.api.Send(m)
}

func (b *Bot) handleCallback(ctx context.Context, cq *tgbotapi.CallbackQuery) {
	_, _ = b.api.Request(tgbotapi.NewCallback(cq.ID, ""))
	uid := cq.From.ID
	data := cq.Data

	switch {
	case data == "menu:main":
		b.clearSession(uid)
		b.sendMainMenu(uid, "منوی اصلی:")
	case data == "buy:list":
		b.showPlansForPurchase(ctx, uid)
	case strings.HasPrefix(data, "buy:plan:"):
		pid, _ := strconv.ParseInt(strings.TrimPrefix(data, "buy:plan:"), 10, 64)
		b.startPurchase(ctx, uid, pid)
	case strings.HasPrefix(data, "buy:dyn:"):
		did, _ := strconv.ParseInt(strings.TrimPrefix(data, "buy:dyn:"), 10, 64)
		b.startDynamicPurchase(ctx, uid, did)
	case data == "buy:randuser":
		b.handleRandomUsername(ctx, uid)
	case data == "trial:claim":
		b.handleTrial(ctx, uid)
	case data == "account:list":
		b.showUserAccounts(ctx, uid)
	case strings.HasPrefix(data, "account:config:"):
		aid, _ := strconv.ParseInt(strings.TrimPrefix(data, "account:config:"), 10, 64)
		b.sendAccountConfig(ctx, uid, aid)
	case strings.HasPrefix(data, "account:renew:"):
		aid, _ := strconv.ParseInt(strings.TrimPrefix(data, "account:renew:"), 10, 64)
		b.startRenewal(ctx, uid, aid)
	case strings.HasPrefix(data, "renew:plan:"):
		parts := strings.Split(strings.TrimPrefix(data, "renew:plan:"), ":")
		if len(parts) == 2 {
			aid, _ := strconv.ParseInt(parts[0], 10, 64)
			pid, _ := strconv.ParseInt(parts[1], 10, 64)
			b.createRenewalOrder(ctx, uid, aid, pid)
		}
	case data == "wallet:info":
		b.showWalletAndReferral(ctx, uid)
	case data == "portal:link":
		b.sendCustomerPortalLink(ctx, uid)
	case data == "support:new":
		sess := b.getSession(uid)
		sess.step = "await_support_ticket"
		b.sendText(uid, "لطفاً پیام پشتیبانی خود را (همراه با نام کاربری سرویس در صورت نیاز) ارسال کنید تا تیکت ثبت شود:")
	case data == "tutorial:show":
		b.sendTutorial(ctx, uid)
	case strings.HasPrefix(data, "pay:discount:"):
		oid, _ := strconv.ParseInt(strings.TrimPrefix(data, "pay:discount:"), 10, 64)
		sess := b.getSession(uid)
		sess.orderID = oid
		sess.step = "await_discount"
		b.sendText(uid, "کد تخفیف خود را وارد کنید:")
	case strings.HasPrefix(data, "pay:card:"):
		oid, _ := strconv.ParseInt(strings.TrimPrefix(data, "pay:card:"), 10, 64)
		b.selectCardPayment(ctx, uid, oid)
	case strings.HasPrefix(data, "pay:wallet:"):
		oid, _ := strconv.ParseInt(strings.TrimPrefix(data, "pay:wallet:"), 10, 64)
		b.payWithWallet(ctx, uid, oid)
	case strings.HasPrefix(data, "pay:oxapay:"):
		oid, _ := strconv.ParseInt(strings.TrimPrefix(data, "pay:oxapay:"), 10, 64)
		b.startOxaPayPayment(ctx, uid, oid)
	case strings.HasPrefix(data, "pay:oxacheck:"):
		oid, _ := strconv.ParseInt(strings.TrimPrefix(data, "pay:oxacheck:"), 10, 64)
		b.checkOxaPayPayment(ctx, uid, oid)
	case strings.HasPrefix(data, "pay:gw:"):
		parts := strings.Split(strings.TrimPrefix(data, "pay:gw:"), ":")
		if len(parts) == 2 {
			provider := parts[0]
			oid, _ := strconv.ParseInt(parts[1], 10, 64)
			b.startIranGatewayPayment(ctx, uid, provider, oid)
		}
	case strings.HasPrefix(data, "pay:stars:"):
		oid, _ := strconv.ParseInt(strings.TrimPrefix(data, "pay:stars:"), 10, 64)
		b.startStarsPayment(ctx, uid, oid)

	// Admin callbacks
	case data == "admin:menu":
		if b.isAdmin(uid) {
			b.sendAdminMenu(uid)
		}
	case data == "admin:stats":
		if b.isAdmin(uid) {
			b.showAdminStats(ctx, uid)
		}
	case data == "admin:orders":
		if b.isAdmin(uid) {
			b.showPendingOrders(ctx, uid)
		}
	case strings.HasPrefix(data, "admin:approve:"):
		if b.isAdmin(uid) {
			oid, _ := strconv.ParseInt(strings.TrimPrefix(data, "admin:approve:"), 10, 64)
			b.approveOrder(ctx, uid, oid)
		}
	case strings.HasPrefix(data, "admin:reject:"):
		if b.isAdmin(uid) {
			oid, _ := strconv.ParseInt(strings.TrimPrefix(data, "admin:reject:"), 10, 64)
			b.rejectOrder(ctx, uid, oid)
		}
	case data == "admin:inbounds":
		if b.isAdmin(uid) {
			b.showPanelInbounds(ctx, uid)
		}
	case data == "admin:plans":
		if b.isAdmin(uid) {
			b.showAdminPlans(ctx, uid)
		}
	case data == "admin:plan:add":
		if b.isAdmin(uid) {
			sess := b.getSession(uid)
			sess.step = "admin_add_plan"
			b.sendText(uid, "اطلاعات پلن جدید را در یک خط با فرمت زیر بفرستید:\n`code | عنوان | protocol | volume_gb | days | price | inbound_id`")
		}
	case strings.HasPrefix(data, "admin:plan:del:"):
		if b.isAdmin(uid) {
			pid, _ := strconv.ParseInt(strings.TrimPrefix(data, "admin:plan:del:"), 10, 64)
			_ = b.store.DeletePlan(ctx, pid)
			b.sendText(uid, "پلن حذف شد.")
			b.showAdminPlans(ctx, uid)
		}
	case data == "admin:testinbound":
		if b.isAdmin(uid) {
			b.showTestInboundSelector(ctx, uid)
		}
	case strings.HasPrefix(data, "admin:settest:"):
		if b.isAdmin(uid) {
			iid := strings.TrimPrefix(data, "admin:settest:")
			_ = b.store.SetSetting(ctx, "test_inbound_id", iid)
			b.sendText(uid, fmt.Sprintf("Inbound تست روی شناسه %s تنظیم شد.", iid))
		}
	case data == "admin:broadcast":
		if b.isAdmin(uid) {
			sess := b.getSession(uid)
			sess.step = "admin_broadcast"
			b.sendText(uid, "متن پیام همگانی را ارسال کنید:")
		}
	}
}

func (b *Bot) handleStatefulMessage(ctx context.Context, msg *tgbotapi.Message) {
	uid := msg.From.ID
	txt := strings.TrimSpace(msg.Text)

	switch txt {
	case "🛒 خرید سرویس":
		b.clearSession(uid)
		b.showPlansForPurchase(ctx, uid)
		return
	case "🎁 اکانت تست رایگان":
		b.clearSession(uid)
		b.handleTrial(ctx, uid)
		return
	case "📱 سرویس‌های من":
		b.clearSession(uid)
		b.showUserAccounts(ctx, uid)
		return
	case "👛 کیف پول و دعوت":
		b.clearSession(uid)
		b.showWalletAndReferral(ctx, uid)
		return
	case "🌐 پنل وب من":
		b.clearSession(uid)
		b.sendCustomerPortalLink(ctx, uid)
		return
	case "💬 پشتیبانی":
		sess := b.getSession(uid)
		sess.step = "await_support_ticket"
		b.sendText(uid, "لطفاً پیام پشتیبانی خود را (همراه با نام کاربری سرویس در صورت نیاز) ارسال کنید تا تیکت ثبت شود:")
		return
	case "📖 آموزش اتصال":
		b.clearSession(uid)
		b.sendTutorial(ctx, uid)
		return
	case "⚙️ پنل مدیریت":
		if b.isAdmin(uid) {
			b.clearSession(uid)
			b.sendAdminMenu(uid)
			return
		}
	}

	sess := b.getSession(uid)

	switch sess.step {
	case "await_dyn_volume":
		ds, err := b.store.GetDynamicService(ctx, sess.dynamicServiceID)
		if err != nil {
			b.clearSession(uid)
			b.sendText(uid, "سرویس یافت نشد.")
			return
		}
		vol, err := strconv.Atoi(strings.TrimSpace(msg.Text))
		if err != nil || vol < ds.MinGB || vol > ds.MaxGB {
			b.sendText(uid, fmt.Sprintf("حجم باید عددی بین %d تا %d گیگابایت باشد:", ds.MinGB, ds.MaxGB))
			return
		}
		sess.customVolumeGB = vol
		sess.step = "await_username"
		b.promptUsername(uid, fmt.Sprintf("حجم انتخابی: %d GB (مبلغ: %d تومان)\nحالا یک نام کاربری انگلیسی (۳ تا ۳۲ کاراکتر) وارد کنید یا از نام کاربری رندوم استفاده کنید:", vol, int64(vol)*ds.PricePerGB))

	case "await_username":
		username := strings.TrimSpace(msg.Text)
		if !usernameRe.MatchString(username) {
			b.promptUsername(uid, "نام کاربری باید بین ۳ تا ۳۲ کاراکتر و فقط شامل حروف انگلیسی، عدد و `_` باشد. دوباره وارد کنید:")
			return
		}
		b.finalizeUsernameSelection(ctx, uid, username, false)

	case "await_discount":
		oid := sess.orderID
		newPrice, pct, err := b.store.ApplyDiscountToOrder(ctx, oid, msg.Text)
		if err != nil {
			b.sendText(uid, "❌ "+err.Error())
			return
		}
		o, err := b.store.GetOrder(ctx, oid)
		if err != nil {
			b.clearSession(uid)
			return
		}
		sess.step = "await_receipt"
		b.sendText(uid, fmt.Sprintf("✅ کد تخفیف (%d%%) اعمال شد! مبلغ جدید: %d تومان", pct, newPrice))
		b.showPaymentOptions(ctx, uid, oid, o.Price, o.PriceUSD)

	case "await_receipt":
		fileID := ""
		if len(msg.Photo) > 0 {
			fileID = msg.Photo[len(msg.Photo)-1].FileID
		} else if msg.Document != nil {
			fileID = msg.Document.FileID
		}
		if fileID == "" {
			b.sendText(uid, "لطفاً تصویر یا فایل رسید پرداخت را ارسال کنید.")
			return
		}
		if err := b.store.AttachReceipt(ctx, sess.orderID, uid, fileID); err != nil {
			b.sendText(uid, "خطا در ثبت رسید: "+err.Error())
			return
		}
		oid := sess.orderID
		b.clearSession(uid)
		go b.saveReceiptFile(oid, fileID)
		b.sendText(uid, fmt.Sprintf("رسید سفارش #%d ثبت شد و پس از تأیید مدیر، سرویس شما ارسال می‌شود.", oid))
		b.notifyAdminsNewReceipt(ctx, oid, fileID)

	case "await_support_ticket":
		text := strings.TrimSpace(msg.Text)
		b.clearSession(uid)
		if text == "" {
			b.sendText(uid, "متن پیام خالی است.")
			return
		}
		tid, err := b.store.CreateSupportTicket(ctx, uid, "پشتیبانی تلگرام", text)
		if err != nil {
			b.sendText(uid, "خطا در ثبت تیکت.")
			return
		}
		b.sendText(uid, fmt.Sprintf("✅ تیکت #%d ثبت شد. همکاران ما به‌زودی پاسخ خواهند داد.", tid))
		for adminID := range b.cfg.AdminIDs {
			b.sendText(adminID, fmt.Sprintf("📩 تیکت پشتیبانی جدید #%d از کاربر %d:\n%s\n\nبرای پاسخ در تلگرام:\n/reply %d متن_پاسخ", tid, uid, text, tid))
		}

	case "admin_add_plan":
		if !b.isAdmin(uid) {
			b.clearSession(uid)
			return
		}
		parts := strings.Split(msg.Text, "|")
		if len(parts) != 7 {
			b.sendText(uid, "فرمت نادرست است. دقیقاً ۷ بخش با `|` جدا شده وارد کنید.")
			return
		}
		vol, err1 := strconv.Atoi(strings.TrimSpace(parts[3]))
		days, err2 := strconv.Atoi(strings.TrimSpace(parts[4]))
		price, err3 := strconv.ParseInt(strings.TrimSpace(parts[5]), 10, 64)
		inboundID, err4 := strconv.Atoi(strings.TrimSpace(parts[6]))
		protocol := strings.ToLower(strings.TrimSpace(parts[2]))
		if err1 != nil || err2 != nil || err3 != nil || err4 != nil || !service.IsSupportedProtocol(protocol) {
			b.sendText(uid, "مقادیر عددی یا پروتکل معتبر نیست.")
			return
		}
		_, err := b.store.CreatePlan(ctx, store.Plan{
			Code:         strings.TrimSpace(parts[0]),
			Title:        strings.TrimSpace(parts[1]),
			Protocol:     protocol,
			VolumeGB:     vol,
			DurationDays: days,
			LimitIP:      2,
			Price:        price,
			InboundID:    inboundID,
		})
		b.clearSession(uid)
		if err != nil {
			b.sendText(uid, "خطا در ذخیره پلن: "+err.Error())
			return
		}
		b.sendText(uid, "پلن با موفقیت اضافه شد.")

	case "admin_broadcast":
		if !b.isAdmin(uid) {
			b.clearSession(uid)
			return
		}
		text := strings.TrimSpace(msg.Text)
		b.clearSession(uid)
		if text == "" {
			b.sendText(uid, "متن پیام خالی است.")
			return
		}
		ids, err := b.store.AllUserIDs(ctx)
		if err != nil {
			b.sendText(uid, "خطا در دریافت لیست کاربران: "+err.Error())
			return
		}
		sent := 0
		for _, target := range ids {
			if _, err := b.api.Send(tgbotapi.NewMessage(target, text)); err == nil {
				sent++
			}
		}
		b.sendText(uid, fmt.Sprintf("پیام همگانی برای %d کاربر ارسال شد.", sent))

	default:
		b.sendMainMenu(uid, "لطفاً از دکمه‌های منو استفاده کنید:")
	}
}

func (b *Bot) effectiveConfig(ctx context.Context) (*config.Config, *oxapay.Client) {
	copyCfg := *b.cfg
	oxa := b.oxapay
	m, err := b.store.GetAllSettings(ctx)
	if err != nil {
		return &copyCfg, oxa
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
	if v := strings.TrimSpace(m["oxapay_merchant_api_key"]); v != "" {
		copyCfg.OxaPayAPIKey = v
	}
	if v, ok := m["oxapay_sandbox"]; ok && v != "" {
		copyCfg.OxaPaySandbox = v == "true" || v == "1"
	}
	if v, ok := m["oxapay_fee_by_payer"]; ok && v != "" {
		copyCfg.OxaPayFeeByPayer = v == "true" || v == "1"
	}
	if copyCfg.OxaPayAPIKey != "" {
		oxa = oxapay.NewClient(copyCfg.OxaPayAPIKey, copyCfg.OxaPaySandbox, copyCfg.OxaPayFeeByPayer)
	}
	return &copyCfg, oxa
}

func (b *Bot) showPlansForPurchase(ctx context.Context, uid int64) {
	plans, _ := b.store.ListPlans(ctx, true)
	dyns, _ := b.store.ListDynamicServices(ctx, true)
	if len(plans) == 0 && len(dyns) == 0 {
		b.sendText(uid, "در حال حاضر پلنی برای فروش ثبت نشده است.")
		return
	}
	var rows [][]tgbotapi.InlineKeyboardButton
	for _, p := range plans {
		vol := "نامحدود"
		if p.VolumeGB > 0 {
			vol = fmt.Sprintf("%d GB", p.VolumeGB)
		}
		days := p.DurationDays
		if days <= 0 {
			days = p.Months * 30
		}
		label := fmt.Sprintf("%s | %s | %d روز | %d تومان", p.Title, vol, days, p.Price)
		rows = append(rows, []tgbotapi.InlineKeyboardButton{
			tgbotapi.NewInlineKeyboardButtonData(label, fmt.Sprintf("buy:plan:%d", p.ID)),
		})
	}
	for _, d := range dyns {
		label := fmt.Sprintf("📊 %s (حجم دلخواه | هر گیگ %d تومان)", d.Title, d.PricePerGB)
		rows = append(rows, []tgbotapi.InlineKeyboardButton{
			tgbotapi.NewInlineKeyboardButtonData(label, fmt.Sprintf("buy:dyn:%d", d.ID)),
		})
	}
	rows = append(rows, []tgbotapi.InlineKeyboardButton{
		tgbotapi.NewInlineKeyboardButtonData("🔙 بازگشت", "menu:main"),
	})
	m := tgbotapi.NewMessage(uid, "پلن یا سرویس حجمی مورد نظر خود را انتخاب کنید:")
	m.ReplyMarkup = tgbotapi.NewInlineKeyboardMarkup(rows...)
	_, _ = b.api.Send(m)
}

func (b *Bot) startPurchase(ctx context.Context, uid, planID int64) {
	plan, err := b.store.GetPlan(ctx, planID)
	if err != nil || !plan.Enabled {
		b.sendText(uid, "پلن انتخاب‌شده در دسترس نیست.")
		return
	}
	sess := b.getSession(uid)
	sess.step = "await_username"
	sess.planID = planID
	sess.dynamicServiceID = 0
	b.promptUsername(uid, fmt.Sprintf("پلن انتخابی: %s\nلطفاً یک نام کاربری انگلیسی (بدون فاصله، ۳ تا ۳۲ کاراکتر) وارد کنید یا از نام کاربری رندوم استفاده کنید:", plan.Title))
}

func (b *Bot) promptUsername(uid int64, text string) {
	m := tgbotapi.NewMessage(uid, text)
	m.ReplyMarkup = tgbotapi.NewInlineKeyboardMarkup([]tgbotapi.InlineKeyboardButton{
		tgbotapi.NewInlineKeyboardButtonData("🎲 استفاده از نام کاربری رندوم", "buy:randuser"),
	})
	_, _ = b.api.Send(m)
}

func shortRandomUsername() string {
	const chars = "abcdefghjkmnpqrstuvwxyz23456789"
	buf := make([]byte, 5)
	_, _ = rand.Read(buf)
	out := make([]byte, 5)
	for i := range buf {
		out[i] = chars[int(buf[i])%len(chars)]
	}
	return "q2_" + string(out)
}

func (b *Bot) handleRandomUsername(ctx context.Context, uid int64) {
	sess := b.getSession(uid)
	if sess.step != "await_username" || (sess.planID == 0 && sess.dynamicServiceID == 0) {
		b.sendText(uid, "ابتدا یک پلن انتخاب کنید.")
		return
	}
	for i := 0; i < 6; i++ {
		candidate := shortRandomUsername()
		if b.finalizeUsernameSelection(ctx, uid, candidate, true) {
			return
		}
	}
	b.promptUsername(uid, "خطا در تولید نام کاربری یکتا؛ لطفاً یک نام کاربری وارد کنید:")
}

func (b *Bot) finalizeUsernameSelection(ctx context.Context, uid int64, username string, silentDuplicate bool) bool {
	sess := b.getSession(uid)
	existsDB, err := b.store.UsernameExistsInDB(ctx, username)
	if err != nil {
		if !silentDuplicate {
			b.sendText(uid, "خطا در بررسی نام کاربری: "+err.Error())
		}
		return false
	}
	if existsDB {
		if !silentDuplicate {
			b.promptUsername(uid, "این نام کاربری قبلاً ثبت شده است. نام دیگری وارد کنید:")
		}
		return false
	}

	var priceToman int64
	var priceUSD float64
	var oid int64

	if sess.dynamicServiceID > 0 {
		ds, err := b.store.GetDynamicService(ctx, sess.dynamicServiceID)
		if err != nil {
			b.clearSession(uid)
			b.sendText(uid, "سرویس یافت نشد.")
			return true
		}
		existsPanel, err := b.panel.UsernameExists(ctx, username, []int{ds.InboundID})
		if err == nil && existsPanel {
			if !silentDuplicate {
				b.promptUsername(uid, "این نام کاربری در پنل 3x-ui وجود دارد. نام دیگری وارد کنید:")
			}
			return false
		}
		oid, err = b.store.CreateCustomOrder(ctx, uid, ds, sess.customVolumeGB, username)
		if err != nil {
			b.sendText(uid, "خطا در ثبت سفارش: "+err.Error())
			return true
		}
		priceToman = int64(sess.customVolumeGB) * ds.PricePerGB
		priceUSD = float64(sess.customVolumeGB) * ds.PriceUSDPerGB
	} else {
		plan, err := b.store.GetPlan(ctx, sess.planID)
		if err != nil {
			b.sendText(uid, "پلن یافت نشد.")
			b.clearSession(uid)
			return true
		}
		existsPanel, err := b.panel.UsernameExists(ctx, username, store.ParseInboundIDs(plan.InboundIDs, plan.InboundID))
		if err == nil && existsPanel {
			if !silentDuplicate {
				b.promptUsername(uid, "این نام کاربری در پنل 3x-ui وجود دارد. نام دیگری وارد کنید:")
			}
			return false
		}
		oid, err = b.store.CreateOrder(ctx, uid, plan, username)
		if err != nil {
			b.sendText(uid, "خطا در ثبت سفارش: "+err.Error())
			return true
		}
		priceToman = plan.Price
		priceUSD = plan.PriceUSD
	}

	sess.orderID = oid
	sess.step = "await_receipt"
	if silentDuplicate {
		b.sendText(uid, fmt.Sprintf("نام کاربری رندوم انتخاب‌شده: %s", username))
	}
	b.showPaymentOptions(ctx, uid, oid, priceToman, priceUSD)
	return true
}

func (b *Bot) startDynamicPurchase(ctx context.Context, uid, dynID int64) {
	ds, err := b.store.GetDynamicService(ctx, dynID)
	if err != nil || !ds.Enabled {
		b.sendText(uid, "سرویس انتخاب‌شده در دسترس نیست.")
		return
	}
	sess := b.getSession(uid)
	sess.step = "await_dyn_volume"
	sess.dynamicServiceID = dynID
	sess.planID = 0
	b.sendText(uid, fmt.Sprintf("سرویس: %s (%d روزه)\nحجم مورد نظر خود را به گیگابایت (بین %d تا %d) وارد کنید:", ds.Title, ds.DurationDays, ds.MinGB, ds.MaxGB))
}

func (b *Bot) showPaymentOptions(ctx context.Context, uid, orderID, priceToman int64, priceUSD float64) {
	cfg, oxa := b.effectiveConfig(ctx)
	var rows [][]tgbotapi.InlineKeyboardButton
	rows = append(rows, []tgbotapi.InlineKeyboardButton{
		tgbotapi.NewInlineKeyboardButtonData("💳 کارت‌به‌کارت", fmt.Sprintf("pay:card:%d", orderID)),
	})

	if oxa.Enabled() && priceUSD > 0 {
		rows[0] = append(rows[0], tgbotapi.NewInlineKeyboardButtonData("🪙 رمزارز (OxaPay)", fmt.Sprintf("pay:oxapay:%d", orderID)))
	}

	if cfg.WebPublicURL != "" {
		var gwRow []tgbotapi.InlineKeyboardButton
		if zp, err := b.store.GetGatewayConfig(ctx, "zarinpal"); err == nil && zp.Enabled && zp.MerchantID != "" {
			gwRow = append(gwRow, tgbotapi.NewInlineKeyboardButtonData("🟢 درگاه زرین‌پال", fmt.Sprintf("pay:gw:zarinpal:%d", orderID)))
		}
		if zb, err := b.store.GetGatewayConfig(ctx, "zibal"); err == nil && zb.Enabled && (zb.MerchantID != "" || zb.Sandbox) {
			gwRow = append(gwRow, tgbotapi.NewInlineKeyboardButtonData("🔵 درگاه زیبال", fmt.Sprintf("pay:gw:zibal:%d", orderID)))
		}
		if len(gwRow) > 0 {
			rows = append(rows, gwRow)
		}
	}

	var extraRow []tgbotapi.InlineKeyboardButton
	if bal, _ := b.store.GetWalletBalance(ctx, uid); bal >= priceToman && priceToman > 0 {
		extraRow = append(extraRow, tgbotapi.NewInlineKeyboardButtonData(fmt.Sprintf("👛 پرداخت با کیف پول (%d ت)", bal), fmt.Sprintf("pay:wallet:%d", orderID)))
	}
	if starsEnabled, _ := b.store.GetSetting(ctx, "stars_enabled"); starsEnabled == "true" && priceUSD > 0 {
		extraRow = append(extraRow, tgbotapi.NewInlineKeyboardButtonData("⭐ Telegram Stars", fmt.Sprintf("pay:stars:%d", orderID)))
	}
	if len(extraRow) > 0 {
		rows = append(rows, extraRow)
	}

	rows = append(rows, []tgbotapi.InlineKeyboardButton{
		tgbotapi.NewInlineKeyboardButtonData("🏷 اعمال کد تخفیف", fmt.Sprintf("pay:discount:%d", orderID)),
	})

	msgText := fmt.Sprintf("سفارش #%d ثبت شد.\nمبلغ تومانی: %d تومان", orderID, priceToman)
	if priceUSD > 0 {
		msgText += fmt.Sprintf("\nمبلغ دلاری (OxaPay): %.2f دلار", priceUSD)
	}
	msgText += "\nروش پرداخت را انتخاب کنید:"

	m := tgbotapi.NewMessage(uid, msgText)
	m.ReplyMarkup = tgbotapi.NewInlineKeyboardMarkup(rows...)
	_, _ = b.api.Send(m)
}

func (b *Bot) selectCardPayment(ctx context.Context, uid, orderID int64) {
	o, err := b.store.GetOrder(ctx, orderID)
	if err != nil || o.TelegramID != uid {
		b.sendText(uid, "سفارش یافت نشد.")
		return
	}
	sess := b.getSession(uid)
	sess.orderID = orderID
	sess.step = "await_receipt"
	b.sendPaymentInstructions(ctx, uid, orderID, o.Price)
}

func (b *Bot) payWithWallet(ctx context.Context, uid, orderID int64) {
	o, err := b.store.GetOrder(ctx, orderID)
	if err != nil || o.TelegramID != uid || o.Status != "awaiting_receipt" {
		b.sendText(uid, "سفارش قابل پرداخت نیست.")
		return
	}
	if err := b.store.DebitWalletForOrder(ctx, uid, o.ID, o.Price); err != nil {
		b.sendText(uid, "❌ "+err.Error())
		return
	}
	b.clearSession(uid)
	b.approveOrder(ctx, uid, o.ID)
}

func (b *Bot) startIranGatewayPayment(ctx context.Context, uid int64, provider string, orderID int64) {
	cfg, _ := b.effectiveConfig(ctx)
	if cfg.WebPublicURL == "" {
		b.sendText(uid, "آدرس وب عمومی (WEB_PUBLIC_URL) تنظیم نشده است.")
		return
	}
	o, err := b.store.GetOrder(ctx, orderID)
	if err != nil || o.TelegramID != uid || o.Status != "awaiting_receipt" {
		b.sendText(uid, "سفارش یافت نشد.")
		return
	}
	gwCfg, err := b.store.GetGatewayConfig(ctx, provider)
	if err != nil || !gwCfg.Enabled {
		b.sendText(uid, "این درگاه در حال حاضر غیرفعال است.")
		return
	}

	buf := make([]byte, 16)
	_, _ = rand.Read(buf)
	token := hex.EncodeToString(buf)
	callbackURL := fmt.Sprintf("%s/payments/callback/%s?token=%s", cfg.WebPublicURL, provider, token)

	res, err := gateways.CreatePayment(ctx, provider, gwCfg.MerchantID, gwCfg.Sandbox, o.Price, callbackURL, fmt.Sprintf("سفارش #%d - %s", o.ID, o.Username))
	if err != nil {
		b.sendText(uid, "خطا در اتصال به درگاه: "+err.Error())
		return
	}
	_ = b.store.CreateGatewayPayment(ctx, o.ID, provider, token, res.Authority, o.Price)
	b.clearSession(uid)
	m := tgbotapi.NewMessage(uid, fmt.Sprintf("لینک پرداخت آنلاین سفارش #%d (%d تومان):\n%s\n\nپس از تکمیل پرداخت، سرویس شما به‌صورت خودکار ارسال می‌شود.", o.ID, o.Price, res.PaymentURL))
	_, _ = b.api.Send(m)
}

func (b *Bot) startStarsPayment(ctx context.Context, uid, orderID int64) {
	o, err := b.store.GetOrder(ctx, orderID)
	if err != nil || o.TelegramID != uid || o.Status != "awaiting_receipt" {
		b.sendText(uid, "سفارش یافت نشد.")
		return
	}
	if o.PriceUSD <= 0 {
		b.sendText(uid, "مبلغ دلاری برای این پلن تنظیم نشده است.")
		return
	}
	starsPerUSDStr, _ := b.store.GetSetting(ctx, "stars_per_usd")
	starsPerUSD, _ := strconv.ParseFloat(strings.TrimSpace(starsPerUSDStr), 64)
	if starsPerUSD <= 0 {
		starsPerUSD = 77
	}
	stars := int(math.Ceil(o.PriceUSD * starsPerUSD))
	if stars < 1 {
		stars = 1
	}
	inv := tgbotapi.NewInvoice(
		uid,
		fmt.Sprintf("سفارش #%d (%s)", o.ID, o.Username),
		fmt.Sprintf("سرویس VPN - %d روز", o.DurationDays),
		fmt.Sprintf("order:%d", o.ID),
		"",
		"start",
		"XTR",
		[]tgbotapi.LabeledPrice{{Label: "VPN", Amount: stars}},
	)
	inv.SuggestedTipAmounts = []int{}
	_, _ = b.api.Send(inv)
}

func (b *Bot) handleStarsSuccess(ctx context.Context, uid int64, payload string) {
	if !strings.HasPrefix(payload, "order:") {
		return
	}
	oid, _ := strconv.ParseInt(strings.TrimPrefix(payload, "order:"), 10, 64)
	_ = b.store.SetOrderStatus(ctx, oid, "review")
	b.approveOrder(ctx, uid, oid)
}

func (b *Bot) startOxaPayPayment(ctx context.Context, uid, orderID int64) {
	_, oxa := b.effectiveConfig(ctx)
	o, err := b.store.GetOrder(ctx, orderID)
	if err != nil || o.TelegramID != uid {
		b.sendText(uid, "سفارش یافت نشد.")
		return
	}
	usd := o.PriceUSD
	if usd <= 0 {
		b.sendText(uid, "مبلغ دلاری برای این پلن تنظیم نشده است.")
		return
	}
	inv, err := oxa.CreateInvoice(ctx, usd, fmt.Sprintf("order-%d", o.ID), fmt.Sprintf("VPN %s", o.Username))
	if err != nil {
		b.sendText(uid, "خطا در ایجاد فاکتور OxaPay: "+err.Error())
		return
	}
	_ = b.store.SetOxaPayTrackID(ctx, o.ID, inv.TrackID)
	b.clearSession(uid)
	m := tgbotapi.NewMessage(uid, fmt.Sprintf("فاکتور رمزارزی سفارش #%d آماده است (مبلغ: %.2f دلار):\n%s\n\nپس از پرداخت، دکمه زیر را بزنید:", o.ID, usd, inv.PayLink))
	m.ReplyMarkup = tgbotapi.NewInlineKeyboardMarkup([]tgbotapi.InlineKeyboardButton{
		tgbotapi.NewInlineKeyboardButtonData("✅ بررسی و تحویل آنی", fmt.Sprintf("pay:oxacheck:%d", o.ID)),
	})
	_, _ = b.api.Send(m)
}

func (b *Bot) checkOxaPayPayment(ctx context.Context, uid, orderID int64) {
	_, oxa := b.effectiveConfig(ctx)
	o, err := b.store.GetOrder(ctx, orderID)
	if err != nil || o.TelegramID != uid {
		b.sendText(uid, "سفارش یافت نشد.")
		return
	}
	if o.Status == "paid" {
		b.sendText(uid, "این سفارش قبلاً تأیید و تحویل شده است.")
		return
	}
	if o.OxaPayTrackID == "" {
		b.sendText(uid, "فاکتور OxaPay برای این سفارش ثبت نشده است.")
		return
	}
	status, err := oxa.Inquiry(ctx, o.OxaPayTrackID)
	if err != nil {
		b.sendText(uid, "خطا در استعلام پرداخت: "+err.Error())
		return
	}
	if !strings.EqualFold(status, "Paid") {
		b.sendText(uid, fmt.Sprintf("وضعیت فعلی پرداخت: %s\nلطفاً پس از تکمیل تراکنش دوباره بررسی کنید.", status))
		return
	}
	_ = b.store.SetOrderStatus(ctx, o.ID, "review")
	b.approveOrder(ctx, uid, o.ID)
}

func (b *Bot) sendPaymentInstructions(ctx context.Context, uid, orderID, price int64) {
	cfg, _ := b.effectiveConfig(ctx)
	card := cfg.CardNumber
	if card == "" {
		card = "تنظیم نشده (با پشتیبانی هماهنگ کنید)"
	}
	bank := cfg.CardBankName
	if bank != "" {
		bank = " (" + bank + ")"
	}
	holder := cfg.CardholderName
	text := fmt.Sprintf(
		"سفارش #%d ثبت شد.\nمبلغ قابل پرداخت: %d تومان\nشماره کارت%s: %s\nبه نام: %s\n\n%s",
		orderID, price, bank, card, holder, cfg.PaymentInstructions,
	)
	b.sendText(uid, text)
}

func (b *Bot) notifyAdminsNewReceipt(ctx context.Context, orderID int64, fileID string) {
	o, err := b.store.GetOrder(ctx, orderID)
	if err != nil {
		return
	}
	caption := fmt.Sprintf(
		"🧾 رسید جدید برای سفارش #%d\nکاربر: %d\nنام کاربری: %s\nپروتکل: %s\nحجم: %d GB | مدت: %d روز\nمبلغ: %d تومان",
		o.ID, o.TelegramID, o.Username, strings.ToUpper(o.Protocol), o.VolumeGB, o.DurationDays, o.Price,
	)
	kb := tgbotapi.NewInlineKeyboardMarkup([]tgbotapi.InlineKeyboardButton{
		tgbotapi.NewInlineKeyboardButtonData("✅ تأیید و ساخت", fmt.Sprintf("admin:approve:%d", o.ID)),
		tgbotapi.NewInlineKeyboardButtonData("❌ رد سفارش", fmt.Sprintf("admin:reject:%d", o.ID)),
	})
	for adminID := range b.cfg.AdminIDs {
		p := tgbotapi.NewPhoto(adminID, tgbotapi.FileID(fileID))
		p.Caption = caption
		p.ReplyMarkup = kb
		if _, err := b.api.Send(p); err != nil {
			m := tgbotapi.NewMessage(adminID, caption)
			m.ReplyMarkup = kb
			_, _ = b.api.Send(m)
		}
	}
}

func (b *Bot) approveOrder(ctx context.Context, adminID, orderID int64) {
	o, err := b.store.GetOrder(ctx, orderID)
	if err != nil {
		b.sendText(adminID, "سفارش پیدا نشد.")
		return
	}
	if o.Status != "review" {
		b.sendText(adminID, fmt.Sprintf("سفارش #%d قبلاً بررسی شده است (%s).", o.ID, o.Status))
		return
	}

	if o.RenewalAccountID > 0 {
		acc, err := b.store.GetAccount(ctx, o.RenewalAccountID)
		if err != nil {
			b.sendText(adminID, "اکانت مبدا یافت نشد.")
			return
		}
		days := o.DurationDays
		if days <= 0 {
			days = o.Months * 30
		}
		newExp, err := service.RenewPanelAccount(ctx, b.panel, acc.InboundID, acc.Protocol, acc.PanelIdentity, acc.ExpiryMS, days, o.VolumeGB)
		if err != nil {
			_ = b.store.SetOrderStatus(ctx, o.ID, "failed")
			b.sendText(adminID, "خطا در تمدید در پنل 3x-ui: "+err.Error())
			return
		}
		_ = b.store.UpdateAccountExpiryAndVolume(ctx, acc.ID, newExp, o.VolumeGB)
		_ = b.store.SetOrderStatus(ctx, o.ID, "paid")
		b.sendText(adminID, fmt.Sprintf("✅ تمدید سفارش #%d انجام شد.", o.ID))
		b.sendText(o.TelegramID, fmt.Sprintf("✅ اشتراک %s شما با موفقیت تمدید شد.", acc.Username))
		return
	}

	effCfg, _ := b.effectiveConfig(ctx)
	res, err := service.ProvisionOrderAccounts(ctx, b.panel, b.store, effCfg, o)
	if err != nil {
		_ = b.store.SetOrderStatus(ctx, o.ID, "failed")
		b.sendText(adminID, "خطا در ساخت اکانت در پنل 3x-ui: "+err.Error())
		return
	}
	_ = b.store.SetOrderStatus(ctx, o.ID, "paid")

	// Single-level referral reward (200,000 Toman non-withdrawable gift on first plan purchase + 10% commission on every plan purchase)
	if payout, _ := b.store.ProcessReferralForPlanPurchase(ctx, o.TelegramID, o.ID, o.Price, 200000, 10); payout != nil {
		var parts []string
		if payout.GiftAdded > 0 {
			parts = append(parts, fmt.Sprintf("🎁 %d تومان شارژ هدیه غیرقابل برداشت", payout.GiftAdded))
		}
		if payout.CommAdded > 0 {
			parts = append(parts, fmt.Sprintf("💵 %d تومان پورسانت ۱۰٪ (قابل برداشت)", payout.CommAdded))
		}
		if len(parts) > 0 {
			b.sendText(payout.ReferrerID, "🎉 پاداش دعوت شما ثبت شد:\n"+strings.Join(parts, "\n"))
		}
	}

	if adminID != o.TelegramID {
		b.sendText(adminID, fmt.Sprintf("✅ سفارش #%d تأیید و اکانت %s ساخته شد.", o.ID, o.Username))
	}
	b.NotifyProvisioned(o.TelegramID, res)
}

func (b *Bot) rejectOrder(ctx context.Context, adminID, orderID int64) {
	o, err := b.store.GetOrder(ctx, orderID)
	if err != nil {
		b.sendText(adminID, "سفارش پیدا نشد.")
		return
	}
	if o.Status != "review" {
		b.sendText(adminID, "سفارش در وضعیت بررسی نیست.")
		return
	}
	_ = b.store.SetOrderStatus(ctx, o.ID, "rejected")
	b.sendText(adminID, fmt.Sprintf("سفارش #%d رد شد.", o.ID))
	b.sendText(o.TelegramID, fmt.Sprintf("❌ رسید سفارش #%d توسط مدیریت رد شد. در صورت نیاز با پشتیبانی تماس بگیرید.", o.ID))
}

func (b *Bot) handleTrial(ctx context.Context, uid int64) {
	claimed, err := b.store.HasClaimedTrial(ctx, uid)
	if err == nil && claimed {
		b.sendText(uid, "شما قبلاً اکانت تست رایگان خود را دریافت کرده‌اید.")
		return
	}
	rawID, _ := b.store.GetSetting(ctx, "test_inbound_id")
	inboundID, err := strconv.Atoi(strings.TrimSpace(rawID))
	if err != nil || inboundID <= 0 {
		b.sendText(uid, "اکانت تست در حال حاضر فعال نیست؛ مدیر باید Inbound تست را تنظیم کند.")
		return
	}
	inb, err := b.panel.GetInbound(ctx, inboundID)
	if err != nil || !inb.Enable {
		b.sendText(uid, "Inbound تست در دسترس نیست.")
		return
	}
	username := fmt.Sprintf("test_%d_%d", uid, time.Now().Unix()%10000)
	created, err := service.CreatePanelAccount(ctx, b.panel, inb.Protocol, inboundID, username, uid, 1, 0, true)
	if err != nil {
		b.sendText(uid, "خطا در ساخت اکانت تست: "+err.Error())
		return
	}
	_ = b.store.MarkTrialClaimed(ctx, uid)
	_, _ = b.store.CreateAccount(ctx, store.Account{
		TelegramID:    uid,
		OrderID:       0,
		InboundID:     inboundID,
		Protocol:      inb.Protocol,
		Username:      created.Email,
		PanelIdentity: created.Identity,
		Credential:    created.Credential,
		SubID:         created.SubID,
		VolumeGB:      1,
		ExpiryMS:      created.ExpiryMS,
	})
	effCfg, _ := b.effectiveConfig(ctx)
	connText, _ := service.RenderConnection(effCfg, inb.Protocol, inb, created.Email, created.Credential, created.Identity, created.SubID)
	b.sendText(uid, "🎁 اکانت تست ۲۴ ساعته (۱ گیگابایت) شما آماده است:\n\n"+connText)
}

func (b *Bot) showUserAccounts(ctx context.Context, uid int64) {
	accs, err := b.store.ListUserAccounts(ctx, uid)
	if err != nil || len(accs) == 0 {
		b.sendText(uid, "هنوز هیچ سرویسی ندارید.")
		return
	}
	for _, a := range accs {
		exp := "بدون انقضا"
		if a.ExpiryMS > 0 {
			exp = time.UnixMilli(a.ExpiryMS).Format("2006-01-02 15:04")
		}
		vol := "نامحدود"
		if a.VolumeGB > 0 {
			vol = fmt.Sprintf("%d GB", a.VolumeGB)
		}
		usage := "نامشخص"
		if tr, err := b.panel.GetClientTraffic(ctx, a.PanelIdentity, a.Username); err == nil {
			usedGB := float64(tr.Up+tr.Down) / (1024 * 1024 * 1024)
			usage = fmt.Sprintf("%.2f GB", usedGB)
		}
		text := fmt.Sprintf(
			"🔹 %s | %s\nحجم کل: %s\nمصرف‌شده: %s\nانقضا: %s\nوضعیت: %s",
			strings.ToUpper(a.Protocol), a.Username, vol, usage, exp, a.Status,
		)
		kb := tgbotapi.NewInlineKeyboardMarkup(
			[]tgbotapi.InlineKeyboardButton{
				tgbotapi.NewInlineKeyboardButtonData("📥 دریافت لینک اتصال", fmt.Sprintf("account:config:%d", a.ID)),
				tgbotapi.NewInlineKeyboardButtonData("🔄 تمدید سرویس", fmt.Sprintf("account:renew:%d", a.ID)),
			},
		)
		m := tgbotapi.NewMessage(uid, text)
		m.ReplyMarkup = kb
		_, _ = b.api.Send(m)
	}
}

func (b *Bot) sendAccountConfig(ctx context.Context, uid, accountID int64) {
	a, err := b.store.GetAccount(ctx, accountID)
	if err != nil || a.TelegramID != uid {
		b.sendText(uid, "اکانت پیدا نشد.")
		return
	}
	inb, err := b.panel.GetInbound(ctx, a.InboundID)
	if err != nil {
		b.sendText(uid, "خطا در دریافت اطلاعات از پنل 3x-ui: "+err.Error())
		return
	}
	effCfg, _ := b.effectiveConfig(ctx)
	text, err := service.RenderConnection(effCfg, a.Protocol, inb, a.Username, a.Credential, a.PanelIdentity, a.SubID)
	if err != nil {
		b.sendText(uid, "خطا در ساخت لینک اتصال: "+err.Error())
		return
	}
	b.sendText(uid, text)
}

func (b *Bot) startRenewal(ctx context.Context, uid, accountID int64) {
	a, err := b.store.GetAccount(ctx, accountID)
	if err != nil || a.TelegramID != uid {
		b.sendText(uid, "اکانت پیدا نشد.")
		return
	}
	plans, err := b.store.ListPlans(ctx, true)
	if err != nil {
		b.sendText(uid, "خطا در دریافت پلن‌ها.")
		return
	}
	var rows [][]tgbotapi.InlineKeyboardButton
	for _, p := range plans {
		if p.InboundID != a.InboundID {
			continue
		}
		label := fmt.Sprintf("%s (%d تومان)", p.Title, p.Price)
		rows = append(rows, []tgbotapi.InlineKeyboardButton{
			tgbotapi.NewInlineKeyboardButtonData(label, fmt.Sprintf("renew:plan:%d:%d", a.ID, p.ID)),
		})
	}
	if len(rows) == 0 {
		b.sendText(uid, "پلنی برای تمدید این Inbound تعریف نشده است.")
		return
	}
	m := tgbotapi.NewMessage(uid, fmt.Sprintf("پلن تمدید برای %s را انتخاب کنید:", a.Username))
	m.ReplyMarkup = tgbotapi.NewInlineKeyboardMarkup(rows...)
	_, _ = b.api.Send(m)
}

func (b *Bot) createRenewalOrder(ctx context.Context, uid, accountID, planID int64) {
	a, err := b.store.GetAccount(ctx, accountID)
	if err != nil || a.TelegramID != uid {
		b.sendText(uid, "اکانت پیدا نشد.")
		return
	}
	p, err := b.store.GetPlan(ctx, planID)
	if err != nil {
		b.sendText(uid, "پلن پیدا نشد.")
		return
	}
	oid, err := b.store.CreateRenewalOrder(ctx, uid, a, p)
	if err != nil {
		b.sendText(uid, "خطا در ثبت سفارش تمدید: "+err.Error())
		return
	}
	sess := b.getSession(uid)
	sess.orderID = oid
	sess.step = "await_receipt"
	b.showPaymentOptions(ctx, uid, oid, p.Price, p.PriceUSD)
}

func (b *Bot) showWalletAndReferral(ctx context.Context, uid int64) {
	ws, _ := b.store.GetWalletSummary(ctx, uid)
	botUser := b.api.Self.UserName
	refLink := fmt.Sprintf("https://t.me/%s?start=ref_%d", botUser, uid)
	text := fmt.Sprintf(
		"👛 موجودی کل کیف پول: %d تومان\n"+
			"💵 موجودی قابل برداشت (کمیسیون ۱۰٪): %d تومان\n"+
			"🎁 شارژ هدیه دعوت (فقط برای خرید): %d تومان\n"+
			"👥 کاربران دعوت‌شده توسط شما: %d نفر\n\n"+
			"🔥 با دعوت هر نفر **۲۰۰,۰۰۰ تومان** شارژ هدیه دریافت کنید + **۱۰ درصد** از پرداختی‌های آینده آن کاربر!\n\n"+
			"🔗 لینک دعوت اختصاصی شما:\n%s",
		ws.TotalBalance, ws.WithdrawableBalance, ws.GiftBalance, ws.InvitedCount, refLink,
	)
	b.sendText(uid, text)
}

func (b *Bot) sendCustomerPortalLink(ctx context.Context, uid int64) {
	cfg, _ := b.effectiveConfig(ctx)
	if cfg.WebPublicURL == "" {
		b.sendText(uid, "آدرس وب‌پنل مشتری هنوز تنظیم نشده است.")
		return
	}
	tok, err := b.store.CreatePortalToken(ctx, uid)
	if err != nil {
		b.sendText(uid, "خطا در ساخت لینک پورتال.")
		return
	}
	b.sendText(uid, fmt.Sprintf("🌐 لینک اختصاصی پنل وب شما (اعتبار ۷ روز):\n%s/portal/%s", cfg.WebPublicURL, tok))
}

func (b *Bot) showAdminStats(ctx context.Context, uid int64) {
	st, err := b.store.GetStats(ctx)
	if err != nil {
		b.sendText(uid, "خطا در دریافت آمار: "+err.Error())
		return
	}
	b.sendText(uid, fmt.Sprintf(
		"📊 آمار سیستم:\n👥 کاربران: %d\n🟢 اکانت‌های فعال: %d\n✅ سفارش‌های پرداخت‌شده: %d\n⏳ در انتظار بررسی: %d\n💰 مجموع فروش: %d تومان",
		st.UsersCount, st.ActiveAccs, st.PaidOrders, st.PendingOrders, st.TotalRevenue,
	))
}

func (b *Bot) showPendingOrders(ctx context.Context, uid int64) {
	orders, err := b.store.ListPendingOrders(ctx)
	if err != nil || len(orders) == 0 {
		b.sendText(uid, "هیچ سفارش در انتظار بررسی وجود ندارد.")
		return
	}
	for _, o := range orders {
		text := fmt.Sprintf("سفارش #%d | کاربر: %d | نام کاربری: %s | مبلغ: %d تومان", o.ID, o.TelegramID, o.Username, o.Price)
		m := tgbotapi.NewMessage(uid, text)
		m.ReplyMarkup = tgbotapi.NewInlineKeyboardMarkup([]tgbotapi.InlineKeyboardButton{
			tgbotapi.NewInlineKeyboardButtonData("✅ تأیید", fmt.Sprintf("admin:approve:%d", o.ID)),
			tgbotapi.NewInlineKeyboardButtonData("❌ رد", fmt.Sprintf("admin:reject:%d", o.ID)),
		})
		_, _ = b.api.Send(m)
	}
}

func (b *Bot) showPanelInbounds(ctx context.Context, uid int64) {
	inbs, err := b.panel.ListInbounds(ctx)
	if err != nil {
		b.sendText(uid, "خطا در اتصال به 3x-ui: "+err.Error())
		return
	}
	if len(inbs) == 0 {
		b.sendText(uid, "هیچ Inboundی در پنل 3x-ui یافت نشد.")
		return
	}
	var lines []string
	for _, inb := range inbs {
		status := "🔴 غیرفعال"
		if inb.Enable {
			status = "🟢 فعال"
		}
		lines = append(lines, fmt.Sprintf("ID: %d | %s | %s | Port: %d | %s", inb.ID, inb.Remark, strings.ToUpper(inb.Protocol), inb.Port, status))
	}
	b.sendText(uid, "🔌 لیست Inboundهای پنل 3x-ui:\n\n"+strings.Join(lines, "\n"))
}

func (b *Bot) showAdminPlans(ctx context.Context, uid int64) {
	plans, _ := b.store.ListPlans(ctx, false)
	var rows [][]tgbotapi.InlineKeyboardButton
	for _, p := range plans {
		rows = append(rows, []tgbotapi.InlineKeyboardButton{
			tgbotapi.NewInlineKeyboardButtonData(fmt.Sprintf("🗑 حذف %s (%s)", p.Title, p.Code), fmt.Sprintf("admin:plan:del:%d", p.ID)),
		})
	}
	rows = append(rows, []tgbotapi.InlineKeyboardButton{
		tgbotapi.NewInlineKeyboardButtonData("➕ افزودن پلن جدید", "admin:plan:add"),
	})
	m := tgbotapi.NewMessage(uid, "📦 مدیریت پلن‌ها:")
	m.ReplyMarkup = tgbotapi.NewInlineKeyboardMarkup(rows...)
	_, _ = b.api.Send(m)
}

func (b *Bot) showTestInboundSelector(ctx context.Context, uid int64) {
	inbs, err := b.panel.ListInbounds(ctx)
	if err != nil {
		b.sendText(uid, "خطا در دریافت Inboundها: "+err.Error())
		return
	}
	var rows [][]tgbotapi.InlineKeyboardButton
	for _, inb := range inbs {
		if !inb.Enable || !service.IsSupportedProtocol(inb.Protocol) {
			continue
		}
		rows = append(rows, []tgbotapi.InlineKeyboardButton{
			tgbotapi.NewInlineKeyboardButtonData(fmt.Sprintf("ID %d: %s (%s)", inb.ID, inb.Remark, inb.Protocol), fmt.Sprintf("admin:settest:%d", inb.ID)),
		})
	}
	if len(rows) == 0 {
		b.sendText(uid, "Inbound فعال سازگار یافت نشد.")
		return
	}
	m := tgbotapi.NewMessage(uid, "Inbound مورد نظر برای اکانت تست را انتخاب کنید:")
	m.ReplyMarkup = tgbotapi.NewInlineKeyboardMarkup(rows...)
	_, _ = b.api.Send(m)
}

func (b *Bot) saveReceiptFile(orderID int64, fileID string) {
	fileURL, err := b.api.GetFileDirectURL(fileID)
	if err != nil {
		return
	}
	resp, err := http.Get(fileURL)
	if err != nil {
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return
	}
	dir := filepath.Join(filepath.Dir(b.cfg.DatabasePath), "receipts")
	_ = os.MkdirAll(dir, 0o755)
	dest := filepath.Join(dir, fmt.Sprintf("order-%d.jpg", orderID))
	f, err := os.Create(dest)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = io.Copy(f, io.LimitReader(resp.Body, 10<<20))
}

func (b *Bot) NotifyProvisioned(chatID int64, res *service.ProvisionedResult) {
	if res == nil {
		return
	}
	caption := "✅ پرداخت شما تأیید شد و اشتراک آماده است:\n\n" + res.Text
	tutKB := tgbotapi.NewInlineKeyboardMarkup([]tgbotapi.InlineKeyboardButton{
		tgbotapi.NewInlineKeyboardButtonData("📖 آموزش اتصال", "tutorial:show"),
	})

	if res.QRTarget != "" && len(caption) <= 1024 {
		if png, err := qrcode.Encode(res.QRTarget, qrcode.Medium, 512); err == nil {
			p := tgbotapi.NewPhoto(chatID, tgbotapi.FileBytes{Name: "qrcode.png", Bytes: png})
			p.Caption = caption
			p.ReplyMarkup = tutKB
			if _, err := b.api.Send(p); err == nil {
				return
			}
		}
	}
	m := tgbotapi.NewMessage(chatID, caption)
	m.ReplyMarkup = tutKB
	_, _ = b.api.Send(m)
}

func (b *Bot) sendTutorial(ctx context.Context, chatID int64) {
	tut, _ := b.store.GetSetting(ctx, "tutorial_text")
	if strings.TrimSpace(tut) == "" {
		tut = "📖 راهنمای اتصال سریع:\n\n" +
			"1️⃣ برنامه مناسب سیستم‌عامل خود را نصب کنید:\n" +
			"• اندروید: v2rayNG یا Hiddify\n" +
			"• آیفون: Streisand یا V2Box\n" +
			"• ویندوز/مک: Hiddify یا v2rayN\n\n" +
			"2️⃣ لینک اشتراک (Subscription) یا لینک کانفیگ را کپی کرده و در برنامه Import (افزودن از کلیپ‌بورد) کنید، یا QR Code را اسکن نمایید."
	}
	b.sendText(chatID, tut)
}

func (b *Bot) NotifyUser(chatID int64, text string) {
	b.sendText(chatID, text)
}

func (b *Bot) sendText(chatID int64, text string) {
	_, _ = b.api.Send(tgbotapi.NewMessage(chatID, text))
}
