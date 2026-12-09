package service

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/amirh55/3xui-sales-bot/internal/config"
	"github.com/amirh55/3xui-sales-bot/internal/xui"
	"github.com/google/uuid"
)

var SupportedProtocols = map[string]string{
	"vless":       "id",
	"vmess":       "id",
	"trojan":      "password",
	"shadowsocks": "email",
}

type CreatedAccount struct {
	Identity   string
	Credential string
	Email      string
	SubID      string
	ExpiryMS   int64
	Client     map[string]any
}

func IsSupportedProtocol(protocol string) bool {
	_, ok := SupportedProtocols[strings.ToLower(strings.TrimSpace(protocol))]
	return ok
}

func GBBytes(gb int) int64 {
	return int64(gb) * 1024 * 1024 * 1024
}

func AddMonthsMS(months int, fromMS int64) int64 {
	var base time.Time
	if fromMS > 0 {
		base = time.UnixMilli(fromMS).UTC()
	} else {
		base = time.Now().UTC()
	}
	return base.AddDate(0, months, 0).UnixMilli()
}

func AddDaysMS(days int, fromMS int64) int64 {
	var base time.Time
	if fromMS > 0 {
		base = time.UnixMilli(fromMS).UTC()
	} else {
		base = time.Now().UTC()
	}
	return base.Add(time.Duration(days) * 24 * time.Hour).UnixMilli()
}

func randomPassword(n int) string {
	const alphabet = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	buf := make([]byte, n)
	_, _ = rand.Read(buf)
	for i := range buf {
		buf[i] = alphabet[int(buf[i])%len(alphabet)]
	}
	return string(buf)
}

func randomBase64(numBytes int) string {
	buf := make([]byte, numBytes)
	_, _ = rand.Read(buf)
	return base64.StdEncoding.EncodeToString(buf)
}

func CreatePanelAccount(
	ctx context.Context,
	panel *xui.Client,
	protocol string,
	inboundID int,
	username string,
	telegramID int64,
	volumeGB int,
	months int,
	trial bool,
) (*CreatedAccount, error) {
	return CreatePanelAccountWithOptions(ctx, panel, protocol, inboundID, username, telegramID, volumeGB, months*30, 1, trial)
}

func CreatePanelAccountWithOptions(
	ctx context.Context,
	panel *xui.Client,
	protocol string,
	inboundID int,
	username string,
	telegramID int64,
	volumeGB int,
	durationDays int,
	limitIP int,
	trial bool,
) (*CreatedAccount, error) {
	return CreatePanelAccountWithSubID(ctx, panel, protocol, inboundID, username, telegramID, volumeGB, durationDays, limitIP, "", trial)
}

func CreatePanelAccountWithSubID(
	ctx context.Context,
	panel *xui.Client,
	protocol string,
	inboundID int,
	username string,
	telegramID int64,
	volumeGB int,
	durationDays int,
	limitIP int,
	subID string,
	trial bool,
) (*CreatedAccount, error) {
	protocol = strings.ToLower(strings.TrimSpace(protocol))
	idField, ok := SupportedProtocols[protocol]
	if !ok {
		return nil, fmt.Errorf("پروتکل پشتیبانی نمی‌شود: %s", protocol)
	}
	if username == "" || len(username) > 64 {
		return nil, errors.New("نام کاربری نامعتبر است")
	}

	inb, err := panel.GetInbound(ctx, inboundID)
	if err != nil {
		return nil, err
	}
	if !inb.Enable || strings.ToLower(inb.Protocol) != protocol {
		return nil, fmt.Errorf("Inbound %d فعال یا از نوع %s نیست", inboundID, protocol)
	}

	if limitIP <= 0 {
		limitIP = 1
	}

	var expiry int64
	if trial {
		expiry = time.Now().UTC().Add(24 * time.Hour).UnixMilli()
	} else if durationDays > 0 {
		expiry = AddDaysMS(durationDays, 0)
	}

	if strings.TrimSpace(subID) == "" {
		subID = strings.ReplaceAll(uuid.NewString(), "-", "")[:16]
	}
	client := map[string]any{
		"email":      username,
		"enable":     true,
		"limitIp":    limitIP,
		"totalGB":    GBBytes(volumeGB),
		"expiryTime": expiry,
		"tgId":       telegramID,
		"subId":      subID,
		"comment":    fmt.Sprintf("Telegram %d", telegramID),
		"reset":      0,
	}

	stream := xui.ParseJSONObject(inb.StreamSettings)
	settings := xui.ParseJSONObject(inb.Settings)
	var credential string

	switch protocol {
	case "vless", "vmess":
		uid := uuid.NewString()
		client["id"] = uid
		credential = uid
		if protocol == "vless" {
			netw := strings.ToLower(asString(stream["network"], "tcp"))
			sec := strings.ToLower(asString(stream["security"], "none"))
			if netw == "tcp" && sec == "reality" {
				client["flow"] = "xtls-rprx-vision"
			} else {
				client["flow"] = ""
			}
		} else {
			client["security"] = "auto"
		}
	case "trojan":
		credential = randomPassword(16)
		client["password"] = credential
	case "shadowsocks":
		method := asString(settings["method"], "")
		if strings.HasPrefix(method, "2022-") {
			keySize := 32
			if strings.Contains(method, "aes-128") {
				keySize = 16
			}
			credential = randomBase64(keySize)
		} else {
			credential = randomPassword(16)
		}
		client["password"] = credential
		client["method"] = ""
	}

	if err := panel.AddClientToInbounds(ctx, []int{inboundID}, client); err != nil {
		return nil, err
	}

	identity := asString(client[idField], "")
	if identity == "" {
		return nil, errors.New("شناسه کلاینت ساخته نشد")
	}

	return &CreatedAccount{
		Identity:   identity,
		Credential: credential,
		Email:      username,
		SubID:      subID,
		ExpiryMS:   expiry,
		Client:     client,
	}, nil
}

func RenewPanelAccount(ctx context.Context, panel *xui.Client, inboundID int, protocol, identity string, currentExpiryMS int64, durationDays, volumeGB int) (int64, error) {
	protocol = strings.ToLower(strings.TrimSpace(protocol))
	idField, ok := SupportedProtocols[protocol]
	if !ok {
		return 0, fmt.Errorf("پروتکل ناشناخته: %s", protocol)
	}
	inb, err := panel.GetInbound(ctx, inboundID)
	if err != nil {
		return 0, err
	}
	settings := xui.ParseJSONObject(inb.Settings)
	clients, _ := settings["clients"].([]any)

	var match map[string]any
	for _, item := range clients {
		cm, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if asString(cm[idField], "") == identity {
			match = cm
			break
		}
	}
	if match == nil {
		return 0, errors.New("حساب در Inbound پنل پیدا نشد؛ تمدید متوقف شد")
	}

	now := time.Now().UTC().UnixMilli()
	cur := currentExpiryMS
	if v := asInt64(match["expiryTime"]); v > cur {
		cur = v
	}
	base := max(now, cur)
	newExpiry := AddDaysMS(durationDays, base)

	match["expiryTime"] = newExpiry
	match["totalGB"] = GBBytes(volumeGB)
	match["enable"] = true
	match["reset"] = 0

	if err := panel.UpdateClient(ctx, inboundID, identity, match); err != nil {
		return 0, err
	}
	return newExpiry, nil
}

func RenderConnection(cfg *config.Config, protocol string, inb *xui.Inbound, username, credential, identity, subID string) (string, error) {
	protocol = strings.ToLower(strings.TrimSpace(protocol))
	if !IsSupportedProtocol(protocol) {
		return "", fmt.Errorf("پروتکل %s در 3x-ui پشتیبانی نمی‌شود", strings.ToUpper(protocol))
	}

	host := resolveHost(cfg, inb)
	if host == "" {
		return "", errors.New("آدرس عمومی سرور VPN مشخص نیست؛ VPN_PUBLIC_HOST را تنظیم کنید")
	}
	port := inb.Port
	settings := xui.ParseJSONObject(inb.Settings)
	stream := xui.ParseJSONObject(inb.StreamSettings)

	network := asString(stream["network"], "tcp")
	security := asString(stream["security"], "none")
	params := url.Values{}
	params.Set("type", network)
	params.Set("security", security)

	sni := host
	var alpn string

	switch security {
	case "tls":
		tlsObj, _ := stream["tlsSettings"].(map[string]any)
		if v := asString(tlsObj["serverName"], ""); v != "" {
			sni = v
		}
		if arr, ok := tlsObj["alpn"].([]any); ok {
			var parts []string
			for _, a := range arr {
				if s := asString(a, ""); s != "" {
					parts = append(parts, s)
				}
			}
			alpn = strings.Join(parts, ",")
		}
	case "reality":
		reality, _ := stream["realitySettings"].(map[string]any)
		inner, _ := reality["settings"].(map[string]any)
		if snList, ok := reality["serverNames"].([]any); ok && len(snList) > 0 {
			if first := asString(snList[0], ""); first != "" {
				sni = first
			}
		} else if v := asString(reality["serverName"], ""); v != "" {
			sni = v
		} else if v := asString(inner["serverName"], ""); v != "" {
			sni = v
		}

		fp := firstStr(asString(inner["fingerprint"], ""), asString(reality["fingerprint"], ""), "chrome")
		pbk := firstStr(asString(inner["publicKey"], ""), asString(reality["publicKey"], ""), "")
		spx := firstStr(asString(inner["spiderX"], ""), asString(reality["spiderX"], ""), "")
		var sid string
		if sids, ok := reality["shortIds"].([]any); ok && len(sids) > 0 {
			sid = asString(sids[0], "")
		}
		params.Set("fp", fp)
		params.Set("pbk", pbk)
		params.Set("sid", sid)
		if spx != "" {
			params.Set("spx", spx)
		}
	}

	if alpn != "" {
		params.Set("alpn", alpn)
	}

	switch network {
	case "ws":
		ws, _ := stream["wsSettings"].(map[string]any)
		params.Set("path", asString(ws["path"], "/"))
		if headers, ok := ws["headers"].(map[string]any); ok {
			if h := asString(headers["Host"], ""); h != "" {
				params.Set("host", h)
			}
		}
	case "grpc", "gun":
		grpcObj, _ := stream["grpcSettings"].(map[string]any)
		params.Set("serviceName", asString(grpcObj["serviceName"], ""))
	case "httpupgrade":
		hu, _ := stream["httpupgradeSettings"].(map[string]any)
		params.Set("path", asString(hu["path"], "/"))
		if h := asString(hu["host"], ""); h != "" {
			params.Set("host", h)
		}
	case "xhttp":
		xh, _ := stream["xhttpSettings"].(map[string]any)
		params.Set("path", asString(xh["path"], "/"))
		if h := asString(xh["host"], ""); h != "" {
			params.Set("host", h)
		}
		if m := asString(xh["mode"], ""); m != "" {
			params.Set("mode", m)
		}
	}

	params.Set("sni", sni)

	matched := findClient(settings, username, identity, credential)
	if subID == "" {
		subID = asString(matched["subId"], "")
	}
	if identity == "" {
		identity = credential
	}

	var out string
	escapedName := url.PathEscape(username)

	switch protocol {
	case "vless":
		params.Set("encryption", "none")
		if flow := asString(matched["flow"], ""); flow != "" {
			params.Set("flow", flow)
		}
		out = fmt.Sprintf("لینک VLESS:\nvless://%s@%s:%d?%s#%s", identity, host, port, params.Encode(), escapedName)
	case "vmess":
		tlsFlag := ""
		if security == "tls" {
			tlsFlag = "tls"
		}
		vmessPayload := map[string]string{
			"v":    "2",
			"ps":   username,
			"add":  host,
			"port": strconv.Itoa(port),
			"id":   identity,
			"aid":  "0",
			"scy":  asString(matched["security"], "auto"),
			"net":  network,
			"type": "none",
			"host": params.Get("host"),
			"path": params.Get("path"),
			"tls":  tlsFlag,
			"sni":  sni,
		}
		raw, _ := json.Marshal(vmessPayload)
		out = "لینک VMess:\nvmess://" + base64.StdEncoding.EncodeToString(raw)
	case "trojan":
		out = fmt.Sprintf("لینک Trojan:\ntrojan://%s@%s:%d?%s#%s", url.PathEscape(credential), host, port, params.Encode(), escapedName)
	case "shadowsocks":
		method := asString(settings["method"], "aes-128-gcm")
		raw := fmt.Sprintf("%s:%s@%s:%d", method, credential, host, port)
		encoded := strings.TrimRight(base64.URLEncoding.EncodeToString([]byte(raw)), "=")
		out = fmt.Sprintf("لینک Shadowsocks:\nss://%s#%s", encoded, escapedName)
	}

	if cfg != nil && cfg.XUISubURL != "" && subID != "" {
		out += fmt.Sprintf("\n\nلینک اشتراک (Subscription):\n%s/%s", cfg.XUISubURL, subID)
	}
	return out, nil
}

func resolveHost(cfg *config.Config, inb *xui.Inbound) string {
	if cfg != nil && cfg.PublicHost != "" {
		return cfg.PublicHost
	}
	listen := strings.TrimSpace(inb.Listen)
	if listen != "" && listen != "0.0.0.0" && listen != "::" && listen != "127.0.0.1" && listen != "localhost" {
		return listen
	}
	if cfg != nil && cfg.XUIBaseURL != "" {
		if u, err := url.Parse(cfg.XUIBaseURL); err == nil {
			h, _, err := net.SplitHostPort(u.Host)
			if err == nil {
				return h
			}
			return u.Hostname()
		}
	}
	return ""
}

func findClient(settings map[string]any, username, identity, credential string) map[string]any {
	clients, _ := settings["clients"].([]any)
	for _, item := range clients {
		cm, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if (username != "" && asString(cm["email"], "") == username) ||
			(identity != "" && asString(cm["id"], "") == identity) ||
			(credential != "" && asString(cm["password"], "") == credential) {
			return cm
		}
	}
	return map[string]any{}
}

func asString(v any, def string) string {
	if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
		return s
	}
	return def
}

func firstStr(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func asInt64(v any) int64 {
	switch t := v.(type) {
	case float64:
		return int64(t)
	case int64:
		return t
	case int:
		return int64(t)
	default:
		return 0
	}
}
