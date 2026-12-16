package model

import (
	crand "crypto/rand"
	"fmt"
	"strings"
)

// NewUUID membuat UUIDv4 acak dari crypto/rand dan mengembalikannya sebagai
// string lowercase berformat hyphenated (format yang sama dengan UUID di
// SQLite aplikasi mobile). Fungsi ini panic bila entropy gagal didapat:
// membuat ID yang bisa ditebak/tebakan ulang lebih buruk daripada crash.
func NewUUID() string {
	var b [16]byte
	if _, err := crand.Read(b[:]); err != nil {
		panic(fmt.Sprintf("model: gagal membaca entropy untuk UUID: %v", err))
	}
	b[6] = (b[6] & 0x0f) | 0x40 // version 4
	b[8] = (b[8] & 0x3f) | 0x80 // variant RFC 4122
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// IsUUID memeriksa format UUID hyphenated 8-4-4-4-12 (huruf besar/kecil lolos).
func IsUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		default:
			isHex := (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
			if !isHex {
				return false
			}
		}
	}
	return true
}

// NormalizeUUID menormalkan UUID ke lowercase. Kolom id di MySQL memakai
// collation ascii_bin (case-sensitive), jadi konsistensi lowercase antara
// id dan foreign key dari berbagai client adalah syarat wajib.
func NormalizeUUID(s string) string {
	return strings.ToLower(strings.TrimSpace(s))
}
