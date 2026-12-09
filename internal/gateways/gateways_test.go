package gateways

import (
	"context"
	"testing"
)

func TestUnsupportedGatewayRejected(t *testing.T) {
	if _, err := CreatePayment(context.Background(), "unknown", "m", true, 10000, "https://cb", "test"); err == nil {
		t.Fatal("expected error for unsupported gateway")
	}
	if _, err := CreatePayment(context.Background(), "zarinpal", "m", true, 0, "https://cb", "test"); err == nil {
		t.Fatal("expected error for zero amount")
	}
}
