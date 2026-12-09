package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/amirh55/3xui-sales-bot/internal/config"
	"github.com/amirh55/3xui-sales-bot/internal/store"
)

func TestWebAdminAuthAndDashboard(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "bot.sqlite3"), nil)
	if err != nil {
		t.Fatalf("Open store: %v", err)
	}
	defer st.Close()

	cfg := &config.Config{
		WebAdminUser:     "admin",
		WebAdminPassword: "secret-password",
		WebCookieSecure:  false,
	}
	srv := NewServer(cfg, st, nil, nil)
	h := srv.Handler()

	// Unauthenticated / redirects to /login
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("expected 303 redirect to /login, got %d", rec.Code)
	}

	// /healthz works without auth
	req = httptest.NewRequest(http.MethodGet, "/healthz", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"status":"ok"`) {
		t.Fatalf("unexpected /healthz: %d %s", rec.Code, rec.Body.String())
	}

	// Login with valid credentials
	form := url.Values{"username": {"admin"}, "password": {"secret-password"}}
	req = httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther || len(rec.Result().Cookies()) == 0 {
		t.Fatalf("expected login redirect with cookie, got %d", rec.Code)
	}
	cookie := rec.Result().Cookies()[0]

	// Authenticated / renders dashboard
	req = httptest.NewRequest(http.MethodGet, "/", nil)
	req.AddCookie(cookie)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "3x-ui Sales Panel") {
		t.Fatalf("expected 200 dashboard, got %d", rec.Code)
	}

	// Authenticated /settings renders settings form
	req = httptest.NewRequest(http.MethodGet, "/settings", nil)
	req.AddCookie(cookie)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "تنظیمات پرداخت کارت‌به‌کارت") {
		t.Fatalf("expected 200 settings page, got %d", rec.Code)
	}
}
