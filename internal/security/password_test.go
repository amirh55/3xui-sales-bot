package security

import "testing"

func TestHashAndVerifyPassword(t *testing.T) {
	hash, err := HashPassword("strongpass123")
	if err != nil {
		t.Fatalf("HashPassword failed: %v", err)
	}
	if !VerifyPassword("strongpass123", hash) {
		t.Fatal("expected valid password to verify")
	}
	if VerifyPassword("wrongpass", hash) {
		t.Fatal("expected wrong password to fail")
	}
}
