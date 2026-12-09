package gateways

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

type PaymentResult struct {
	Authority  string
	PaymentURL string
}

type VerifyResult struct {
	Success bool
	RefID   string
}

var httpClient = &http.Client{Timeout: 15 * time.Second}

func CreatePayment(ctx context.Context, provider, merchantID string, sandbox bool, amountToman int64, callbackURL, description string) (*PaymentResult, error) {
	if amountToman <= 0 {
		return nil, errors.New("مبلغ پرداخت نامعتبر است")
	}
	amountRial := amountToman * 10
	switch strings.ToLower(provider) {
	case "zarinpal":
		apiBase := "https://api.zarinpal.com/pg/v4/payment"
		payBase := "https://www.zarinpal.com/pg/StartPay/"
		if sandbox {
			apiBase = "https://sandbox.zarinpal.com/pg/v4/payment"
			payBase = "https://sandbox.zarinpal.com/pg/StartPay/"
		}
		raw, err := postJSON(ctx, apiBase+"/request.json", map[string]any{
			"merchant_id":  merchantID,
			"amount":       amountRial,
			"callback_url": callbackURL,
			"description":  description,
		})
		if err != nil {
			return nil, err
		}
		var resp struct {
			Data struct {
				Code      int    `json:"code"`
				Authority string `json:"authority"`
			} `json:"data"`
			Errors json.RawMessage `json:"errors"`
		}
		if err := json.Unmarshal(raw, &resp); err != nil {
			return nil, err
		}
		if resp.Data.Code != 100 || resp.Data.Authority == "" {
			return nil, fmt.Errorf("خطای زرین‌پال (code=%d): %s", resp.Data.Code, string(resp.Errors))
		}
		return &PaymentResult{
			Authority:  resp.Data.Authority,
			PaymentURL: payBase + resp.Data.Authority,
		}, nil

	case "zibal":
		merchant := merchantID
		if sandbox {
			merchant = "zibal"
		}
		raw, err := postJSON(ctx, "https://gateway.zibal.ir/v1/request", map[string]any{
			"merchant":    merchant,
			"amount":      amountRial,
			"callbackUrl": callbackURL,
			"description": description,
		})
		if err != nil {
			return nil, err
		}
		var resp struct {
			Result  int    `json:"result"`
			Message string `json:"message"`
			TrackID any    `json:"trackId"`
		}
		if err := json.Unmarshal(raw, &resp); err != nil {
			return nil, err
		}
		if resp.Result != 100 {
			return nil, fmt.Errorf("خطای زیبال (%d): %s", resp.Result, resp.Message)
		}
		track := fmt.Sprintf("%v", resp.TrackID)
		return &PaymentResult{
			Authority:  track,
			PaymentURL: "https://gateway.zibal.ir/start/" + track,
		}, nil
	default:
		return nil, fmt.Errorf("درگاه پشتیبانی نمی‌شود: %s", provider)
	}
}

func VerifyPayment(ctx context.Context, provider, merchantID string, sandbox bool, amountToman int64, authority string) (*VerifyResult, error) {
	amountRial := amountToman * 10
	switch strings.ToLower(provider) {
	case "zarinpal":
		apiBase := "https://api.zarinpal.com/pg/v4/payment"
		if sandbox {
			apiBase = "https://sandbox.zarinpal.com/pg/v4/payment"
		}
		raw, err := postJSON(ctx, apiBase+"/verify.json", map[string]any{
			"merchant_id": merchantID,
			"amount":      amountRial,
			"authority":   authority,
		})
		if err != nil {
			return nil, err
		}
		var resp struct {
			Data struct {
				Code  int `json:"code"`
				RefID any `json:"ref_id"`
			} `json:"data"`
		}
		if err := json.Unmarshal(raw, &resp); err != nil {
			return nil, err
		}
		if resp.Data.Code == 100 || resp.Data.Code == 101 {
			return &VerifyResult{Success: true, RefID: fmt.Sprintf("%v", resp.Data.RefID)}, nil
		}
		return &VerifyResult{Success: false}, nil

	case "zibal":
		merchant := merchantID
		if sandbox {
			merchant = "zibal"
		}
		raw, err := postJSON(ctx, "https://gateway.zibal.ir/v1/verify", map[string]any{
			"merchant": merchant,
			"trackId":  authority,
		})
		if err != nil {
			return nil, err
		}
		var resp struct {
			Result    int   `json:"result"`
			Amount    int64 `json:"amount"`
			RefNumber any   `json:"refNumber"`
		}
		if err := json.Unmarshal(raw, &resp); err != nil {
			return nil, err
		}
		if (resp.Result == 100 || resp.Result == 201) && (resp.Amount == 0 || resp.Amount == amountRial) {
			return &VerifyResult{Success: true, RefID: fmt.Sprintf("%v", resp.RefNumber)}, nil
		}
		return &VerifyResult{Success: false}, nil
	default:
		return nil, fmt.Errorf("درگاه پشتیبانی نمی‌شود: %s", provider)
	}
}

func postJSON(ctx context.Context, endpoint string, payload any) ([]byte, error) {
	b, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("خطای HTTP %d از درگاه پرداخت", resp.StatusCode)
	}
	return raw, nil
}
