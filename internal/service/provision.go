package service

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/amirh55/3xui-sales-bot/internal/config"
	"github.com/amirh55/3xui-sales-bot/internal/store"
	"github.com/amirh55/3xui-sales-bot/internal/xui"
	"github.com/google/uuid"
)

type ProvisionedResult struct {
	SubURL      string
	FirstConfig string
	Text        string
	QRTarget    string
}

// ProvisionOrderAccounts creates a client on all selected inbounds of an order
// using a single shared subId so 3x-ui merges them into one subscription link,
// returning the subscription link and ONLY the first config link.
func ProvisionOrderAccounts(
	ctx context.Context,
	panel *xui.Client,
	st *store.Store,
	cfg *config.Config,
	o *store.Order,
) (*ProvisionedResult, error) {
	inboundIDs := store.ParseInboundIDs(o.InboundIDs, o.InboundID)
	if len(inboundIDs) == 0 {
		return nil, fmt.Errorf("هیچ Inboundی برای سفارش #%d ثبت نشده است", o.ID)
	}

	days := o.DurationDays
	if days <= 0 {
		days = o.Months * 30
	}
	var expiry int64
	if days > 0 {
		expiry = AddDaysMS(days, 0)
	}
	limitIP := o.LimitIP
	if limitIP <= 0 {
		limitIP = 1
	}

	sharedSubID := strings.ReplaceAll(uuid.NewString(), "-", "")[:16]
	clientUUID := uuid.NewString()
	pass := randomPassword(16)

	firstInb, err := panel.GetInbound(ctx, inboundIDs[0])
	if err != nil {
		return nil, fmt.Errorf("خطا در دریافت Inbound %d: %w", inboundIDs[0], err)
	}
	firstProto := strings.ToLower(strings.TrimSpace(firstInb.Protocol))
	stream := xui.ParseJSONObject(firstInb.StreamSettings)

	client := map[string]any{
		"email":      o.Username,
		"enable":     true,
		"limitIp":    limitIP,
		"totalGB":    GBBytes(o.VolumeGB),
		"expiryTime": expiry,
		"tgId":       o.TelegramID,
		"subId":      sharedSubID,
		"comment":    fmt.Sprintf("Telegram %d", o.TelegramID),
		"reset":      0,
		"id":         clientUUID,
		"password":   pass,
	}
	if firstProto == "vless" {
		netw := strings.ToLower(asString(stream["network"], "tcp"))
		sec := strings.ToLower(asString(stream["security"], "none"))
		if netw == "tcp" && sec == "reality" {
			client["flow"] = "xtls-rprx-vision"
		}
	}

	if err := panel.AddClientToInbounds(ctx, inboundIDs, client); err != nil {
		return nil, fmt.Errorf("خطا در ساخت اکانت در پنل 3x-ui: %w", err)
	}

	identity := clientUUID
	credential := clientUUID
	if firstProto == "trojan" || firstProto == "shadowsocks" {
		credential = pass
		if firstProto == "trojan" {
			identity = pass
		} else {
			identity = o.Username
		}
	}

	if _, err := st.CreateAccount(ctx, store.Account{
		TelegramID:    o.TelegramID,
		OrderID:       o.ID,
		InboundID:     inboundIDs[0],
		Protocol:      firstProto,
		Username:      o.Username,
		PanelIdentity: identity,
		Credential:    credential,
		SubID:         sharedSubID,
		VolumeGB:      o.VolumeGB,
		ExpiryMS:      expiry,
	}); err != nil {
		return nil, err
	}

	cfgNoSub := *cfg
	cfgNoSub.XUISubURL = ""

	firstConfig, _ := RenderConnection(&cfgNoSub, firstProto, firstInb, o.Username, credential, identity, sharedSubID)
	subURL := ""
	if cfg != nil && cfg.XUISubURL != "" {
		subURL = fmt.Sprintf("%s/%s", cfg.XUISubURL, sharedSubID)
	}

	var parts []string
	if subURL != "" {
		parts = append(parts, "🔗 لینک اشتراک (Subscription):\n"+subURL)
	}
	if firstConfig != "" {
		parts = append(parts, firstConfig)
	}
	text := strings.Join(parts, "\n\n")
	if text == "" {
		text = fmt.Sprintf("اکانت %s ساخته شد (اعتبار تا %s).", o.Username, time.UnixMilli(expiry).Format("2006-01-02"))
	}

	qrTarget := subURL
	if qrTarget == "" {
		qrTarget = firstConfig
	}

	return &ProvisionedResult{
		SubURL:      subURL,
		FirstConfig: firstConfig,
		Text:        text,
		QRTarget:    qrTarget,
	}, nil
}
