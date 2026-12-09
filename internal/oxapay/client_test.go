package oxapay

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestCreateInvoiceAndInquiry(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/merchants/request":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"result":  100,
				"message": "Successful",
				"trackId": "987654",
				"payLink": "https://pay.oxapay.com/1234",
			})
		case "/merchants/inquiry":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"result": 100,
				"status": "Paid",
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	c := NewClient("LAFF_TEST_KEY", false, true)
	c.baseURL = srv.URL

	inv, err := c.CreateInvoice(context.Background(), 2.0, "order-1", "VPN Plan")
	if err != nil {
		t.Fatalf("CreateInvoice failed: %v", err)
	}
	if inv.TrackID != "987654" || inv.PayLink == "" {
		t.Fatalf("unexpected invoice: %+v", inv)
	}

	status, err := c.Inquiry(context.Background(), inv.TrackID)
	if err != nil || status != "Paid" {
		t.Fatalf("expected Paid, got %q err=%v", status, err)
	}
}
