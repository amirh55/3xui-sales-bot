package bot

import (
	"context"
	"fmt"
	"log"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/amirh55/3xui-sales-bot/internal/config"
	"github.com/amirh55/3xui-sales-bot/internal/oxapay"
	"github.com/amirh55/3xui-sales-bot/internal/service"
	"github.com/amirh55/3xui-sales-bot/internal/store"
	"github.com/amirh55/3xui-sales-bot/internal/xui"
	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"
)

var usernameRe = regexp.MustCompile(`^[A-Za-z0-9_]{3,32}$`)

type userSession struct {
	step          string
	planID        int64
	orderID       int64
	accountID     int64
	newPlanDraft  store.Plan
	broadcastText string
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
	_ = b.store.UpsertUser(ctx, uid, msg.From.UserName, fullName)

	if msg.IsCommand() {
		switch msg.Command() {
		case "start":
			b.clearSession(uid)
			b.sendMainMenu(uid, "به ربات فروش VPN (متصل به پنل 3x-ui) خوش آمدید. یکی از گزینه‌های زیر را انتخاب کنید:")
		case "admin":
			if !b.isAdmin(uid) {
				b.sendText(uid, "شما دسترسی مدیریت ندارید.")
				return
			}
			b.clearSession(uid)
			b.sendAdminMenu(uid)
		default:
			b.sendMainMenu(uid, "دستور ناشناخته است. از منوی زیر استفاده کنید:")
		}
		return
	}

	b.handleStatefulMessage(ctx, msg)
}

func (b *Bot) sendMainMenu(chatID int64, text string) {
	rows := [][]tgbotapi.InlineKeyboardButton{
		{
			tgbotapi.NewInlineKeyboardButtonData("🛒 خرید سرویس", "buy:list"),
			tgbotapi.NewInlineKeyboardButtonData("🎁 اکانت تست رایگان", "trial:claim"),
		},
		{
			tgbotapi.NewInlineKeyboardButtonData("📱 سرویس‌های من", "account:list"),
			tgbotapi.NewInlineKeyboardButtonData("💬 پشتیبانی", "support:info"),
		},
	}
	if b.isAdmin(chatID) {
		rows = append(rows, []tgbotapi.InlineKeyboardButton{
			tgbotapi.NewInlineKeyboardButtonData("⚙️ پنل مدیریت", "admin:menu"),
		})
	}
	m := tgbotapi.NewMessage(chatID, text)
	m.ReplyMarkup = tgbotapi.NewInlineKeyboardMarkup(rows...)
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
	case strings.HasPrefix(data, "pay:card:"):
		oid, _ := strconv.ParseInt(strings.TrimPrefix(data, "pay:card:"), 10, 64)
		b.selectCardPayment(ctx, uid, oid)
	case strings.HasPrefix(data, "pay:oxapay:"):
		oid, _ := strconv.ParseInt(strings.TrimPrefix(data, "pay:oxapay:"), 10, 64)
		b.startOxaPayPayment(ctx, uid, oid)
	case strings.HasPrefix(data, "pay:oxacheck:"):
		oid, _ := strconv.ParseInt(strings.TrimPrefix(data, "pay:oxacheck:"), 10, 64)
		b.checkOxaPayPayment(ctx, uid, oid)
	case data == "support:info":
		b.sendText(uid, "برای دریافت پشتیبانی، پیام خود را با ذکر نام کاربری سرویس ارسال کنید تا ادمین بررسی کند.")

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
			b.sendText(uid, "اطلاعات پلن جدید را در یک خط با فرمت زیر بفرستید:\n`code | عنوان | protocol | volume_gb | months | price | inbound_id`\nمثال:\n`vless-1m-20g | VLESS 1 ماهه 20 گیگ | vless | 20 | 1 | 120000 | 1`")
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
	sess := b.getSession(uid)

	switch sess.step {
	case "await_username":
		username := strings.TrimSpace(msg.Text)
		if !usernameRe.MatchString(username) {
			b.sendText(uid, "نام کاربری باید بین ۳ تا ۳۲ کاراکتر و فقط شامل حروف انگلیسی، عدد و `_` باشد. دوباره وارد کنید:")
			return
		}
		existsDB, err := b.store.UsernameExistsInDB(ctx, username)
		if err != nil {
			b.sendText(uid, "خطا در بررسی نام کاربری: "+err.Error())
			return
		}
		if existsDB {
			b.sendText(uid, "این نام کاربری قبلاً ثبت شده است. نام دیگری وارد کنید:")
			return
		}
		plan, err := b.store.GetPlan(ctx, sess.planID)
		if err != nil {
			b.sendText(uid, "پلن یافت نشد.")
			b.clearSession(uid)
			return
		}
		existingPanel, err := b.panel.ExistingUsernames(ctx, []int{plan.InboundID})
		if err == nil && existingPanel[strings.ToLower(username)] {
			b.sendText(uid, "این نام کاربری در پنل 3x-ui وجود دارد. نام دیگری وارد کنید:")
			return
		}

		oid, err := b.store.CreateOrder(ctx, uid, plan, username)
		if err != nil {
			b.sendText(uid, "خطا در ثبت سفارش: "+err.Error())
			return
		}
		sess.orderID = oid
		sess.step = "await_receipt"
		b.showPaymentOptions(ctx, uid, oid, plan.Price, plan.PriceUSD)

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
		b.sendText(uid, fmt.Sprintf("رسید سفارش #%d ثبت شد و پس از تأیید مدیر، سرویس شما ارسال می‌شود.", oid))
		b.notifyAdminsNewReceipt(ctx, oid, fileID)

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
		months, err2 := strconv.Atoi(strings.TrimSpace(parts[4]))
		price, err3 := strconv.ParseInt(strings.TrimSpace(parts[5]), 10, 64)
		inboundID, err4 := strconv.Atoi(strings.TrimSpace(parts[6]))
		protocol := strings.ToLower(strings.TrimSpace(parts[2]))
		if err1 != nil || err2 != nil || err3 != nil || err4 != nil || !service.IsSupportedProtocol(protocol) {
			b.sendText(uid, "مقادیر عددی یا پروتکل (vless/vmess/trojan/shadowsocks) معتبر نیست.")
			return
		}
		_, err := b.store.CreatePlan(ctx, store.Plan{
			Code:      strings.TrimSpace(parts[0]),
			Title:     strings.TrimSpace(parts[1]),
			Protocol:  protocol,
			VolumeGB:  vol,
			Months:    months,
			Price:     price,
			InboundID: inboundID,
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

func (b *Bot) showPlansForPurchase(ctx context.Context, uid int64) {
	plans, err := b.store.ListPlans(ctx, true)
	if err != nil || len(plans) == 0 {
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
	rows = append(rows, []tgbotapi.InlineKeyboardButton{
		tgbotapi.NewInlineKeyboardButtonData("🔙 بازگشت", "menu:main"),
	})
	m := tgbotapi.NewMessage(uid, "پلن مورد نظر خود را انتخاب کنید:")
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
	b.sendText(uid, fmt.Sprintf("پلن انتخابی: %s\nلطفاً یک نام کاربری انگلیسی (بدون فاصله، ۳ تا ۳۲ کاراکتر) وارد کنید:", plan.Title))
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
	if v, ok := m["dollar_rate_toman"]; ok && strings.TrimSpace(v) != "" {
		if rate, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64); err == nil {
			copyCfg.DollarRateToman = rate
		}
	}
	if v, ok := m["oxapay_merchant_api_key"]; ok && strings.TrimSpace(v) != "" {
		copyCfg.OxaPayAPIKey = strings.TrimSpace(v)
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

func (b *Bot) showPaymentOptions(ctx context.Context, uid, orderID, priceToman int64, priceUSD float64) {
	cfg, oxa := b.effectiveConfig(ctx)
	if oxa.Enabled() && (priceUSD > 0 || cfg.DollarRateToman > 0) {
		usd := priceUSD
		if usd <= 0 && cfg.DollarRateToman > 0 {
			usd = float64(priceToman) / float64(cfg.DollarRateToman)
		}
		text := fmt.Sprintf(
			"سفارش #%d ثبت شد.\nمبلغ: %d تومان (معادل %.2f دلار)\nروش پرداخت را انتخاب کنید:",
			orderID, priceToman, usd,
		)
		kb := tgbotapi.NewInlineKeyboardMarkup(
			[]tgbotapi.InlineKeyboardButton{
				tgbotapi.NewInlineKeyboardButtonData("💳 کارت‌به‌کارت", fmt.Sprintf("pay:card:%d", orderID)),
				tgbotapi.NewInlineKeyboardButtonData("🪙 رمزارز (OxaPay)", fmt.Sprintf("pay:oxapay:%d", orderID)),
			},
		)
		m := tgbotapi.NewMessage(uid, text)
		m.ReplyMarkup = kb
		_, _ = b.api.Send(m)
		return
	}
	b.sendPaymentInstructions(ctx, uid, orderID, priceToman)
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

func (b *Bot) startOxaPayPayment(ctx context.Context, uid, orderID int64) {
	cfg, oxa := b.effectiveConfig(ctx)
	o, err := b.store.GetOrder(ctx, orderID)
	if err != nil || o.TelegramID != uid {
		b.sendText(uid, "سفارش یافت نشد.")
		return
	}
	usd := o.PriceUSD
	if usd <= 0 && cfg.DollarRateToman > 0 {
		usd = float64(o.Price) / float64(cfg.DollarRateToman)
	}
	if usd <= 0 {
		b.sendText(uid, "مبلغ دلاری برای این سفارش تنظیم نشده است.")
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
		"🧾 رسید جدید برای سفارش #%d\nکاربر: %d\nنام کاربری: %s\nپروتکل: %s\nحجم: %d GB | مدت: %d ماه\nمبلغ: %d تومان",
		o.ID, o.TelegramID, o.Username, strings.ToUpper(o.Protocol), o.VolumeGB, o.Months, o.Price,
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

	days := o.DurationDays
	if days <= 0 {
		days = o.Months * 30
	}
	created, err := service.CreatePanelAccountWithOptions(ctx, b.panel, o.Protocol, o.InboundID, o.Username, o.TelegramID, o.VolumeGB, days, o.LimitIP, false)
	if err != nil {
		_ = b.store.SetOrderStatus(ctx, o.ID, "failed")
		b.sendText(adminID, "خطا در ساخت اکانت در پنل 3x-ui: "+err.Error())
		return
	}
	_, err = b.store.CreateAccount(ctx, store.Account{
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
	if err != nil {
		b.sendText(adminID, "اکانت در پنل ساخته شد ولی ذخیره در دیتابیس خطا داد: "+err.Error())
		return
	}
	_ = b.store.SetOrderStatus(ctx, o.ID, "paid")

	inb, err := b.panel.GetInbound(ctx, o.InboundID)
	var connText string
	if err == nil {
		effCfg, _ := b.effectiveConfig(ctx)
		connText, _ = service.RenderConnection(effCfg, o.Protocol, inb, created.Email, created.Credential, created.Identity, created.SubID)
	}
	b.sendText(adminID, fmt.Sprintf("✅ سفارش #%d تأیید و اکانت %s ساخته شد.", o.ID, created.Email))
	b.sendText(o.TelegramID, "✅ پرداخت شما تأیید شد و اشتراک آماده است:\n\n"+connText)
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

func (b *Bot) NotifyUser(chatID int64, text string) {
	b.sendText(chatID, text)
}

func (b *Bot) sendText(chatID int64, text string) {
	_, _ = b.api.Send(tgbotapi.NewMessage(chatID, text))
}
