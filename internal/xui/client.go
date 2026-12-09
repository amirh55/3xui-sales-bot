package xui

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

var uuidRe = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

type Inbound struct {
	ID             int             `json:"id"`
	Up             int64           `json:"up"`
	Down           int64           `json:"down"`
	Total          int64           `json:"total"`
	Remark         string          `json:"remark"`
	Enable         bool            `json:"enable"`
	ExpiryTime     int64           `json:"expiryTime"`
	Listen         string          `json:"listen"`
	Port           int             `json:"port"`
	Protocol       string          `json:"protocol"`
	Settings       json.RawMessage `json:"settings"`
	StreamSettings json.RawMessage `json:"streamSettings"`
	Tag            string          `json:"tag"`
}

type ClientTraffic struct {
	ID         int    `json:"id"`
	InboundID  int    `json:"inboundId"`
	Enable     bool   `json:"enable"`
	Email      string `json:"email"`
	Up         int64  `json:"up"`
	Down       int64  `json:"down"`
	ExpiryTime int64  `json:"expiryTime"`
	Total      int64  `json:"total"`
	Reset      int    `json:"reset"`
}

type apiResponse struct {
	Success bool            `json:"success"`
	Msg     string          `json:"msg"`
	Obj     json.RawMessage `json:"obj"`
}

type Client struct {
	baseURL  string
	username string
	password string
	apiToken string
	http     *http.Client

	mu       sync.Mutex
	loggedIn bool
}

func NewClient(baseURL, username, password string, verifyTLS bool) *Client {
	return NewClientWithAuth(baseURL, username, password, "", verifyTLS)
}

func NewClientWithAuth(baseURL, username, password, apiToken string, verifyTLS bool) *Client {
	jar, _ := cookiejar.New(nil)
	tr := &http.Transport{
		TLSClientConfig: &tls.Config{InsecureSkipVerify: !verifyTLS},
	}
	return &Client{
		baseURL:  strings.TrimRight(baseURL, "/"),
		username: username,
		password: password,
		apiToken: strings.TrimSpace(apiToken),
		http: &http.Client{
			Timeout:   25 * time.Second,
			Jar:       jar,
			Transport: tr,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
}

func (c *Client) Login(ctx context.Context) error {
	form := url.Values{}
	form.Set("username", c.username)
	form.Set("password", c.password)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/login", strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("X-Requested-With", "XMLHttpRequest")
	req.Header.Set("Accept", "application/json")

	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	res, err := decodeAPIResponse(resp)
	if err != nil {
		return err
	}
	var loginObj struct {
		TwoFactorRequired bool `json:"twoFactorRequired"`
	}
	if len(res.Obj) > 0 && res.Obj[0] == '{' {
		_ = json.Unmarshal(res.Obj, &loginObj)
		if loginObj.TwoFactorRequired {
			return errors.New("احراز هویت دو مرحله‌ای (2FA) در پنل 3x-ui فعال است و پشتیبانی نمی‌شود")
		}
	}

	c.mu.Lock()
	c.loggedIn = true
	c.mu.Unlock()
	return nil
}

func (c *Client) doForm(ctx context.Context, method, path string, form url.Values) (*apiResponse, error) {
	if c.apiToken == "" {
		c.mu.Lock()
		needLogin := !c.loggedIn
		c.mu.Unlock()
		if needLogin {
			if err := c.Login(ctx); err != nil {
				return nil, err
			}
		}
	}

	resp, err := c.send(ctx, method, path, form)
	if err != nil {
		return nil, err
	}
	if c.apiToken == "" && (resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusNotFound ||
		(resp.StatusCode >= 300 && resp.StatusCode < 400)) {
		resp.Body.Close()
		c.mu.Lock()
		c.loggedIn = false
		c.mu.Unlock()
		if err := c.Login(ctx); err != nil {
			return nil, err
		}
		resp, err = c.send(ctx, method, path, form)
		if err != nil {
			return nil, err
		}
	}
	defer resp.Body.Close()
	return decodeAPIResponse(resp)
}

func (c *Client) send(ctx context.Context, method, path string, form url.Values) (*http.Response, error) {
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, body)
	if err != nil {
		return nil, err
	}
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if c.apiToken != "" {
		req.Header.Set("Authorization", "Bearer "+c.apiToken)
	}
	req.Header.Set("X-Requested-With", "XMLHttpRequest")
	req.Header.Set("Accept", "application/json")
	return c.http.Do(req)
}

func decodeAPIResponse(resp *http.Response) (*apiResponse, error) {
	if resp.StatusCode == http.StatusNotFound {
		return nil, errors.New("پاسخ 404 پنل؛ Base Path یا مسیر API 3x-ui را بررسی کنید")
	}
	if resp.StatusCode == http.StatusUnauthorized {
		return nil, errors.New("احراز هویت پنل ناموفق بود (401)")
	}
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return nil, errors.New("پنل درخواست را به صفحه ورود هدایت کرد")
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("خطای HTTP %d از پنل: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var out apiResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("پاسخ پنل JSON معتبر نیست: %w", err)
	}
	if !out.Success {
		msg := strings.TrimSpace(out.Msg)
		if msg == "" {
			msg = "درخواست پنل رد شد"
		}
		return nil, errors.New(msg)
	}
	return &out, nil
}

func (c *Client) ListInbounds(ctx context.Context) ([]Inbound, error) {
	res, err := c.doForm(ctx, http.MethodGet, "/panel/api/inbounds/list", nil)
	if err != nil {
		return nil, err
	}
	var list []Inbound
	if err := json.Unmarshal(res.Obj, &list); err != nil {
		return nil, fmt.Errorf("ساختار لیست Inbound نامعتبر است: %w", err)
	}
	return list, nil
}

func (c *Client) GetInbound(ctx context.Context, id int) (*Inbound, error) {
	res, err := c.doForm(ctx, http.MethodGet, fmt.Sprintf("/panel/api/inbounds/get/%d", id), nil)
	if err != nil {
		return nil, err
	}
	var inb Inbound
	if err := json.Unmarshal(res.Obj, &inb); err != nil {
		return nil, fmt.Errorf("ساختار Inbound نامعتبر است: %w", err)
	}
	return &inb, nil
}

func (c *Client) ExistingUsernames(ctx context.Context, inboundIDs []int) (map[string]bool, error) {
	seenIDs := make(map[int]bool)
	for _, id := range inboundIDs {
		if id > 0 {
			seenIDs[id] = true
		}
	}
	list, err := c.ListInbounds(ctx)
	if err != nil {
		return nil, err
	}
	for _, row := range list {
		if row.ID > 0 {
			seenIDs[row.ID] = true
		}
	}

	names := make(map[string]bool)
	for id := range seenIDs {
		inb, err := c.GetInbound(ctx, id)
		if err != nil {
			return nil, err
		}
		settings := ParseJSONObject(inb.Settings)
		clients, _ := settings["clients"].([]any)
		for _, item := range clients {
			cm, ok := item.(map[string]any)
			if !ok {
				continue
			}
			for _, key := range []string{"id", "email", "comment"} {
				if val, ok := cm[key].(string); ok && val != "" {
					names[strings.ToLower(val)] = true
				}
			}
		}
	}
	return names, nil
}

// UsernameExists checks panel-wide whether a client email already exists on 3x-ui.
func (c *Client) UsernameExists(ctx context.Context, email string, inboundIDs []int) (bool, error) {
	email = strings.TrimSpace(email)
	if email == "" {
		return false, nil
	}

	// 1. Newer 3x-ui (/panel/api/clients/get/{email})
	if c.apiToken != "" || c.loggedIn {
		resp, err := c.send(ctx, http.MethodGet, "/panel/api/clients/get/"+url.PathEscape(email), nil)
		if err == nil {
			defer resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
				var out apiResponse
				if json.Unmarshal(raw, &out) == nil {
					if out.Success && len(out.Obj) > 0 && string(out.Obj) != "null" {
						return true, nil
					}
					return false, nil
				}
			}
		}
	}

	// 2. Classic 3x-ui (/panel/api/inbounds/getClientTraffics/{email})
	if res, err := c.doForm(ctx, http.MethodGet, "/panel/api/inbounds/getClientTraffics/"+url.PathEscape(email), nil); err == nil {
		if len(res.Obj) > 0 && string(res.Obj) != "null" && res.Obj[0] == '{' {
			return true, nil
		}
		return false, nil
	}

	// 3. Fallback: scan inbounds
	names, err := c.ExistingUsernames(ctx, inboundIDs)
	if err != nil {
		return false, err
	}
	return names[strings.ToLower(email)], nil
}

func (c *Client) doJSON(ctx context.Context, method, path string, payload any) (*apiResponse, int, error) {
	if c.apiToken == "" {
		c.mu.Lock()
		needLogin := !c.loggedIn
		c.mu.Unlock()
		if needLogin {
			if err := c.Login(ctx); err != nil {
				return nil, 0, err
			}
		}
	}

	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, 0, err
	}
	sendJSON := func() (*http.Response, error) {
		req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, bytes.NewReader(raw))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		if c.apiToken != "" {
			req.Header.Set("Authorization", "Bearer "+c.apiToken)
		}
		req.Header.Set("X-Requested-With", "XMLHttpRequest")
		req.Header.Set("Accept", "application/json")
		return c.http.Do(req)
	}

	resp, err := sendJSON()
	if err != nil {
		return nil, 0, err
	}
	if c.apiToken == "" && (resp.StatusCode == http.StatusUnauthorized || (resp.StatusCode >= 300 && resp.StatusCode < 400)) {
		resp.Body.Close()
		c.mu.Lock()
		c.loggedIn = false
		c.mu.Unlock()
		if err := c.Login(ctx); err != nil {
			return nil, 0, err
		}
		resp, err = sendJSON()
		if err != nil {
			return nil, 0, err
		}
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, http.StatusNotFound, errors.New("404")
	}
	res, err := decodeAPIResponse(resp)
	return res, resp.StatusCode, err
}

func (c *Client) AddClientToInbounds(ctx context.Context, inboundIDs []int, client map[string]any) error {
	_, status, err := c.doJSON(ctx, http.MethodPost, "/panel/api/clients/add", map[string]any{
		"client":     client,
		"inboundIds": inboundIDs,
	})
	if err == nil {
		return nil
	}
	if status != http.StatusNotFound {
		return err
	}
	// Fallback to standard 3x-ui /panel/api/inbounds/addClient
	for _, iid := range inboundIDs {
		if err := c.AddClient(ctx, iid, client); err != nil {
			return err
		}
	}
	return nil
}

func (c *Client) AddClient(ctx context.Context, inboundID int, client map[string]any) error {
	payload, err := json.Marshal(map[string]any{"clients": []map[string]any{client}})
	if err != nil {
		return err
	}
	form := url.Values{}
	form.Set("id", strconv.Itoa(inboundID))
	form.Set("settings", string(payload))
	_, err = c.doForm(ctx, http.MethodPost, "/panel/api/inbounds/addClient", form)
	return err
}

func (c *Client) UpdateClient(ctx context.Context, inboundID int, identity string, client map[string]any) error {
	if email, ok := client["email"].(string); ok && email != "" {
		_, status, err := c.doJSON(ctx, http.MethodPost, "/panel/api/clients/update/"+url.PathEscape(email), client)
		if err == nil {
			return nil
		}
		if status != http.StatusNotFound {
			return err
		}
	}
	payload, err := json.Marshal(map[string]any{"clients": []map[string]any{client}})
	if err != nil {
		return err
	}
	form := url.Values{}
	form.Set("id", strconv.Itoa(inboundID))
	form.Set("settings", string(payload))
	path := "/panel/api/inbounds/updateClient/" + url.PathEscape(identity)
	_, err = c.doForm(ctx, http.MethodPost, path, form)
	return err
}

func (c *Client) DeleteClient(ctx context.Context, inboundID int, identity string) error {
	path := fmt.Sprintf("/panel/api/inbounds/%d/delClient/%s", inboundID, url.PathEscape(identity))
	_, err := c.doForm(ctx, http.MethodPost, path, nil)
	return err
}

func (c *Client) DeleteClientByEmail(ctx context.Context, email string, inboundID int, identity string) error {
	if strings.TrimSpace(email) != "" {
		_, status, err := c.doJSON(ctx, http.MethodPost, "/panel/api/clients/del/"+url.PathEscape(email), map[string]any{})
		if err == nil {
			return nil
		}
		if status != http.StatusNotFound {
			return err
		}
	}
	return c.DeleteClient(ctx, inboundID, identity)
}

func (c *Client) ResetClientTraffic(ctx context.Context, inboundID int, email string) error {
	path := fmt.Sprintf("/panel/api/inbounds/%d/resetClientTraffic/%s", inboundID, url.PathEscape(email))
	_, err := c.doForm(ctx, http.MethodPost, path, nil)
	return err
}

func (c *Client) GetOnlineClients(ctx context.Context) ([]string, error) {
	res, err := c.doForm(ctx, http.MethodPost, "/panel/api/inbounds/onlines", nil)
	if err != nil {
		return nil, err
	}
	var emails []string
	if len(res.Obj) > 0 && string(res.Obj) != "null" {
		if err := json.Unmarshal(res.Obj, &emails); err != nil {
			return nil, err
		}
	}
	return emails, nil
}

func (c *Client) GetClientTraffic(ctx context.Context, identity, email string) (*ClientTraffic, error) {
	email = strings.TrimSpace(email)
	identity = strings.TrimSpace(identity)

	if email != "" {
		if res, err := c.doForm(ctx, http.MethodGet, "/panel/api/clients/traffic/"+url.PathEscape(email), nil); err == nil && len(res.Obj) > 0 && res.Obj[0] == '{' {
			var tr ClientTraffic
			if json.Unmarshal(res.Obj, &tr) == nil {
				return &tr, nil
			}
		}
		res, err := c.doForm(ctx, http.MethodGet, "/panel/api/inbounds/getClientTraffics/"+url.PathEscape(email), nil)
		if err == nil && len(res.Obj) > 0 && res.Obj[0] == '{' {
			var tr ClientTraffic
			if json.Unmarshal(res.Obj, &tr) == nil {
				return &tr, nil
			}
		}
	}

	if identity != "" && uuidRe.MatchString(identity) {
		res, err := c.doForm(ctx, http.MethodGet, "/panel/api/inbounds/getClientTrafficsById/"+url.PathEscape(identity), nil)
		if err == nil && len(res.Obj) > 0 {
			if res.Obj[0] == '[' {
				var list []ClientTraffic
				if json.Unmarshal(res.Obj, &list) == nil && len(list) > 0 {
					return &list[0], nil
				}
			} else if res.Obj[0] == '{' {
				var tr ClientTraffic
				if json.Unmarshal(res.Obj, &tr) == nil {
					return &tr, nil
				}
			}
		}
	}

	if identity != "" && email == "" {
		res, err := c.doForm(ctx, http.MethodGet, "/panel/api/inbounds/getClientTraffics/"+url.PathEscape(identity), nil)
		if err == nil && len(res.Obj) > 0 && res.Obj[0] == '{' {
			var tr ClientTraffic
			if json.Unmarshal(res.Obj, &tr) == nil {
				return &tr, nil
			}
		}
	}

	return nil, errors.New("اطلاعات مصرف حساب در پنل 3x-ui یافت نشد")
}

// ParseJSONObject handles both JSON objects and JSON-encoded strings (as 3x-ui stores settings/streamSettings).
func ParseJSONObject(raw json.RawMessage) map[string]any {
	out := make(map[string]any)
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return out
	}
	if trimmed[0] == '"' {
		var s string
		if json.Unmarshal(raw, &s) == nil {
			_ = json.Unmarshal([]byte(s), &out)
		}
		return out
	}
	_ = json.Unmarshal(raw, &out)
	return out
}
