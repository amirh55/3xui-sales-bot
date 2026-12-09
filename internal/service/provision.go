package service

import (
	"context"
	"fmt"
	"strings"

	"github.com/amirh55/3xui-sales-bot/internal/config"
	"github.com/amirh55/3xui-sales-bot/internal/store"
	"github.com/amirh55/3xui-sales-bot/internal/xui"
	"github.com/google/uuid"
)

// ProvisionOrderAccounts creates client accounts on all selected inbounds of an order,
// sharing a single subId so 3x-ui merges them into one subscription link.
func ProvisionOrderAccounts(
	ctx context.Context,
	panel *xui.Client,
	st *store.Store,
	cfg *config.Config,
	o *store.Order,
) (string, error) {
	inboundIDs := store.ParseInboundIDs(o.InboundIDs, o.InboundID)
	if len(inboundIDs) == 0 {
		return "", fmt.Errorf("هیچ Inboundی برای سفارش #%d ثبت نشده است", o.ID)
	}

	days := o.DurationDays
	if days <= 0 {
		days = o.Months * 30
	}
	sharedSubID := strings.ReplaceAll(uuid.NewString(), "-", "")[:16]

	cfgNoSub := *cfg
	cfgNoSub.XUISubURL = ""

	var links []string
	for idx, iid := range inboundIDs {
		inb, err := panel.GetInbound(ctx, iid)
		if err != nil {
			return "", fmt.Errorf("خطا در دریافت Inbound %d: %w", iid, err)
		}
		proto := strings.ToLower(strings.TrimSpace(inb.Protocol))
		email := o.Username
		if idx > 0 {
			email = fmt.Sprintf("%s_%d", o.Username, iid)
		}
		created, err := CreatePanelAccountWithSubID(
			ctx, panel, proto, iid, email, o.TelegramID, o.VolumeGB, days, o.LimitIP, sharedSubID, false,
		)
		if err != nil {
			return "", fmt.Errorf("خطا در ساخت اکانت روی Inbound %d: %w", iid, err)
		}
		if _, err := st.CreateAccount(ctx, store.Account{
			TelegramID:    o.TelegramID,
			OrderID:       o.ID,
			InboundID:     iid,
			Protocol:      proto,
			Username:      created.Email,
			PanelIdentity: created.Identity,
			Credential:    created.Credential,
			SubID:         sharedSubID,
			VolumeGB:      o.VolumeGB,
			ExpiryMS:      created.ExpiryMS,
		}); err != nil {
			return "", err
		}

		if txt, err := RenderConnection(&cfgNoSub, proto, inb, created.Email, created.Credential, created.Identity, sharedSubID); err == nil {
			links = append(links, txt)
		}
	}

	out := strings.Join(links, "\n\n")
	if cfg != nil && cfg.XUISubURL != "" {
		out += fmt.Sprintf("\n\n🔗 لینک اشتراک یکپارچه (Subscription):\n%s/%s", cfg.XUISubURL, sharedSubID)
	}
	return out, nil
}
