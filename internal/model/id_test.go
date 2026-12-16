package model

import "testing"

func TestNewUUIDValidUniqueLowercase(t *testing.T) {
	seen := make(map[string]bool)
	for i := 0; i < 200; i++ {
		id := NewUUID()
		if !IsUUID(id) {
			t.Fatalf("NewUUID menghasilkan format tidak valid: %q", id)
		}
		if id != NormalizeUUID(id) {
			t.Fatalf("NewUUID harus lowercase: %q", id)
		}
		if seen[id] {
			t.Fatalf("NewUUID menghasilkan duplikat: %q", id)
		}
		seen[id] = true
	}
}

func TestIsUUID(t *testing.T) {
	cases := []struct {
		input string
		want  bool
	}{
		{"11111111-1111-1111-1111-111111111111", true},
		{"AAAABBBB-CCCC-DDDD-EEEE-FFFFFFFFFFFF", true},  // huruf besar lolos; normalisasi urusan pemanggil
		{"11111111111111111111111111111111", false},     // tanpa hyphen
		{"11111111-1111-1111-1111-11111111111", false},  // terlalu pendek
		{"zzzzzzzz-zzzz-zzzz-zzzz-zzzzzzzzzzzz", false}, // bukan hex
		{"", false},
	}
	for _, tc := range cases {
		if got := IsUUID(tc.input); got != tc.want {
			t.Errorf("IsUUID(%q) = %v, mau %v", tc.input, got, tc.want)
		}
	}
}

func TestHashSessionToken(t *testing.T) {
	a := HashSessionToken("token-rahasia")
	b := HashSessionToken("token-rahasia")
	if a != b {
		t.Fatalf("hash tidak deterministik: %q vs %q", a, b)
	}
	if len(a) != 64 {
		t.Fatalf("hash SHA-256 hex harus 64 karakter, dapat %d (%q)", len(a), a)
	}
	for _, c := range a {
		isHex := (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')
		if !isHex {
			t.Fatalf("hash berisi karakter non-hex %q pada %q", c, a)
		}
	}
	if HashSessionToken("token-lain") == a {
		t.Fatal("token berbeda menghasilkan hash sama")
	}
}
