package xui

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestClientLoginTrafficAndSessionRefresh(t *testing.T) {
	loginCount := 0
	expired := true

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/login"):
			loginCount++
			expired = false
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "obj": map[string]any{}})
		case strings.Contains(r.URL.Path, "/panel/api/inbounds/getClientTraffics/buyer_01"):
			if expired {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"obj":     map[string]any{"up": 100, "down": 200, "total": 1000, "email": "buyer_01"},
			})
		case strings.Contains(r.URL.Path, "/panel/api/inbounds/getClientTrafficsById/11111111-1111-1111-1111-111111111111"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"obj":     []map[string]any{{"up": 300, "down": 400, "total": 2000}},
			})
		case strings.HasSuffix(r.URL.Path, "/panel/api/inbounds/list"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"obj":     []map[string]any{{"id": 1, "protocol": "vless", "enable": true, "port": 443}},
			})
		case strings.HasSuffix(r.URL.Path, "/panel/api/inbounds/get/1"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"obj": map[string]any{
					"id":       1,
					"protocol": "vless",
					"enable":   true,
					"port":     443,
					"settings": `{"clients":[{"email":"ExistingUser","id":"11111111-1111-1111-1111-111111111111"}]}`,
				},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	client := NewClient(srv.URL+"/mybase", "admin", "secret", true)
	ctx := context.Background()

	tr1, err := client.GetClientTraffic(ctx, "11111111-1111-1111-1111-111111111111", "buyer_01")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if tr1.Up != 100 || tr1.Down != 200 {
		t.Fatalf("unexpected traffic: %+v", tr1)
	}

	// Simulate expired session -> should auto re-login on 401
	expired = true
	tr1Again, err := client.GetClientTraffic(ctx, "", "buyer_01")
	if err != nil || tr1Again.Up != 100 {
		t.Fatalf("expected auto re-login to succeed, got err=%v", err)
	}
	if loginCount < 2 {
		t.Fatalf("expected at least 2 logins after 401 refresh, got %d", loginCount)
	}

	// UUID-only fallback returning a JSON array
	tr2, err := client.GetClientTraffic(ctx, "11111111-1111-1111-1111-111111111111", "")
	if err != nil || tr2.Up != 300 || tr2.Down != 400 {
		t.Fatalf("expected UUID array fallback to succeed, got tr=%+v err=%v", tr2, err)
	}

	names, err := client.ExistingUsernames(ctx, []int{1})
	if err != nil || !names["existinguser"] {
		t.Fatalf("expected existinguser in names, got %v err=%v", names, err)
	}

	exists, err := client.UsernameExists(ctx, "buyer_01", []int{1})
	if err != nil || !exists {
		t.Fatalf("expected buyer_01 to exist, got exists=%v err=%v", exists, err)
	}
}
