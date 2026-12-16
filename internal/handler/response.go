// Package handler berisi HTTP handler: parsing request, validasi input,
// pemetaan error bisnis ke status HTTP, dan penulisan respons JSON.
package handler

import (
	"encoding/json"
	"net"
	"net/http"
	"strings"
)

// writeJSON menulis payload sebagai JSON dengan status yang diberikan.
func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

// writeError menulis bentuk error yang konsisten di seluruh API:
// {"error":"<code>","message":"<pesan untuk pengguna>"}.
// Field "error" adalah kode stabil yang aman dibandingkan client.
func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]string{"error": code, "message": message})
}

// clientIP mengambil IP client sebenarnya. Di production aplikasi selalu
// berada di belakang Nginx yang mengatur X-Forwarded-For; di luar itu
// RemoteAddr dipakai apa adanya. Nginx memakai $proxy_add_x_forwarded_for,
// yang MENAMBAHKAN IP asli di akhir rantai, jadi elemen terakhir yang
// dipercaya — elemen awal bisa disuntik client yang nakal.
func clientIP(r *http.Request) string {
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		parts := strings.Split(xff, ",")
		for i := len(parts) - 1; i >= 0; i-- {
			if ip := strings.TrimSpace(parts[i]); ip != "" {
				return ip
			}
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}
