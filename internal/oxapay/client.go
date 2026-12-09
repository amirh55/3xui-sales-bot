package oxapay

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

const defaultBaseURL = "https://api.oxapay.com"

type Client struct {
	baseURL    string
	apiKey     string
	sandbox    bool
	feeByPayer bool
	http       *http.Client
}

type Invoice struct {
	TrackID string
	PayLink string
}

func NewClient(apiKey string, sandbox, feeByPayer bool) *Client {
	return &Client{
		baseURL:    defaultBaseURL,
		apiKey:     strings.TrimSpace(apiKey),
		sandbox:    sandbox,
		feeByPayer: feeByPayer,
		http:       &http.Client{Timeout: 20 * time.Second},
	}
}

func (c *Client) Enabled() bool {
	return c != nil && c.apiKey != ""
}

func (c *Client) CreateInvoice(ctx context.Context, amountUSD float64, orderID, description string) (*Invoice, error) {
	if !c.Enabled() {
		return nil, errors.New("درگاه OxaPay پیکربندی نشده است")
	}
	feeFlag := 0
	if c.feeByPayer {
		feeFlag = 1
	}
	payload := map[string]any{
		"merchant":       c.apiKey,
		"amount":         amountUSD,
		"currency":       "USD",
		"lifeTime":       60,
		"feePaidByPayer": feeFlag,
		"orderId":        orderID,
		"description":    description,
		"sandbox":        c.sandbox,
	}
	raw, err := c.postJSON(ctx, "/merchants/request", payload)
	if err != nil {
		return nil, err
	}
	var resp struct {
		Result  int    `json:"result"`
		Message string `json:"message"`
		TrackID any    `json:"trackId"`
		PayLink string `json:"payLink"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, err
	}
	if resp.Result != 100 || resp.PayLink == "" {
		return nil, fmt.Errorf("خطای OxaPay (%d): %s", resp.Result, resp.Message)
	}
	return &Invoice{
		TrackID: fmt.Sprintf("%v", resp.TrackID),
		PayLink: resp.PayLink,
	}, nil
}

func (c *Client) Inquiry(ctx context.Context, trackID string) (string, error) {
	if !c.Enabled() {
		return "", errors.New("درگاه OxaPay پیکربندی نشده است")
	}
	payload := map[string]any{
		"merchant": c.apiKey,
		"trackId":  trackID,
	}
	raw, err := c.postJSON(ctx, "/merchants/inquiry", payload)
	if err != nil {
		return "", err
	}
	var resp struct {
		Result  int    `json:"result"`
		Message string `json:"message"`
		Status  string `json:"status"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return "", err
	}
	if resp.Result != 100 {
		return "", fmt.Errorf("خطای استعلام OxaPay (%d): %s", resp.Result, resp.Message)
	}
	return resp.Status, nil
}

func (c *Client) postJSON(ctx context.Context, path string, payload any) ([]byte, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("خطای HTTP %d از OxaPay", resp.StatusCode)
	}
	return raw, nil
}
