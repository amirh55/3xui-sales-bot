package service

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/amirh55/3xui-sales-bot/internal/config"
	"github.com/amirh55/3xui-sales-bot/internal/xui"
)

func TestCreateAndRenderAll3XUIProtocols(t *testing.T) {
	protocols := []string{"vless", "vmess", "trojan", "shadowsocks"}
	for _, proto := range protocols {
		t.Run(proto, func(t *testing.T) {
			var addedSettings string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch {
				case strings.HasSuffix(r.URL.Path, "/login"):
					_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "obj": map[string]any{}})
				case strings.HasSuffix(r.URL.Path, "/panel/api/inbounds/get/1"):
					_ = json.NewEncoder(w).Encode(map[string]any{
						"success": true,
						"obj": map[string]any{
							"id":             1,
							"protocol":       proto,
							"enable":         true,
							"port":           443,
							"settings":       `{"method":"2022-blake3-aes-128-gcm"}`,
							"streamSettings": `{"network":"tcp","security":"reality"}`,
						},
					})
				case strings.HasSuffix(r.URL.Path, "/panel/api/inbounds/addClient"):
					_ = r.ParseForm()
					addedSettings = r.FormValue("settings")
					_ = json.NewEncoder(w).Encode(map[string]any{"success": true})
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer srv.Close()

			panel := xui.NewClient(srv.URL, "admin", "pass", true)
			created, err := CreatePanelAccount(context.Background(), panel, proto, 1, "buyer_1", 12345, 20, 1, false)
			if err != nil {
				t.Fatalf("CreatePanelAccount(%s) failed: %v", proto, err)
			}
			if created.Identity == "" || created.Credential == "" || !strings.Contains(addedSettings, "buyer_1") {
				t.Fatalf("unexpected created account: %+v", created)
			}
			if proto == "vless" && created.Client["flow"] != "xtls-rprx-vision" {
				t.Fatalf("expected xtls-rprx-vision flow for vless reality tcp, got %v", created.Client["flow"])
			}
		})
	}
}

func TestRenderVLESSRealityAndSubscriptionURL(t *testing.T) {
	cfg := &config.Config{
		PublicHost: "vpn.example.com",
		XUIBaseURL: "https://panel.example.com:2053",
		XUISubURL:  "https://panel.example.com:2096/sub",
	}
	inb := &xui.Inbound{
		ID:       1,
		Protocol: "vless",
		Enable:   true,
		Port:     443,
		Settings: json.RawMessage(`{"clients":[{"id":"11111111-1111-1111-1111-111111111111","email":"ali_01","flow":"xtls-rprx-vision","subId":"subxyz"}]}`),
		StreamSettings: json.RawMessage(`{
			"network":"tcp",
			"security":"reality",
			"realitySettings":{
				"serverNames":["www.google.com"],
				"shortIds":["a1b2c3"],
				"settings":{"publicKey":"PUBKEY123","fingerprint":"chrome","spiderX":"/"}
			}
		}`),
	}

	out, err := RenderConnection(cfg, "vless", inb, "ali_01", "11111111-1111-1111-1111-111111111111", "11111111-1111-1111-1111-111111111111", "subxyz")
	if err != nil {
		t.Fatalf("RenderConnection failed: %v", err)
	}
	for _, want := range []string{
		"vless://11111111-1111-1111-1111-111111111111@vpn.example.com:443",
		"pbk=PUBKEY123",
		"sni=www.google.com",
		"sid=a1b2c3",
		"flow=xtls-rprx-vision",
		"https://panel.example.com:2096/sub/subxyz",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("expected output to contain %q, got:\n%s", want, out)
		}
	}
}
