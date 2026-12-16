package middleware

import (
	"net/http"
	"strconv"
	"sync"
	"time"
)

// DailyLimiter adalah rate limiter in-memory per kunci (email sesi)
// per hari kalender UTC, khusus melindungi kuota gratis Gemini.
//
// Desain sadar batasnya: state hanya ada di memori proses. Restart
// aplikasi mereset hitungan hari itu — bisa diterima untuk aplikasi
// personal single-instance; bila nanti multi-instance, limiter ini
// harus pindah ke Redis/DB. Limit <= 0 berarti limiter dimatikan.
type DailyLimiter struct {
	mu     sync.Mutex
	limit  int
	counts map[string]dailyCount
}

type dailyCount struct {
	day   string // format 2006-01-02 UTC
	count int
}

func NewDailyLimiter(limit int) *DailyLimiter {
	return &DailyLimiter{limit: limit, counts: make(map[string]dailyCount)}
}

// Handler membungkus endpoint yang dibatasi. Request yang ditolak
// mendapat 429 + header Retry-After menuju tengah malam UTC berikutnya.
func (l *DailyLimiter) Handler(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if l.limit <= 0 {
			next.ServeHTTP(w, r)
			return
		}
		if !l.allow(limiterKey(r)) {
			w.Header().Set("Retry-After", strconv.Itoa(secondsUntilUTCMidnight(time.Now().UTC())))
			writeError(w, http.StatusTooManyRequests, "rate_limited",
				"Batas analisis foto hari ini telah tercapai. Coba lagi besok (UTC).")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// allow mencatat satu percobaan dan melaporkan apakah masih dalam kuota.
// Percobaan yang lolos dihitung sebelum handler jalan, sehingga request
// yang gagal di Gemini pun ikut terhitung: kuota gratis adalah yang
// dilindungi, bukan hanya request yang sukses.
func (l *DailyLimiter) allow(key string) bool {
	today := time.Now().UTC().Format("2006-01-02")

	l.mu.Lock()
	defer l.mu.Unlock()

	// Bersihkan entri hari lain agar map tidak tumbuh tanpa batas
	// pada proses yang hidup lama.
	if len(l.counts) > 10000 {
		for k, v := range l.counts {
			if v.day != today {
				delete(l.counts, k)
			}
		}
	}

	entry, ok := l.counts[key]
	if !ok || entry.day != today {
		entry = dailyCount{day: today, count: 0}
	}
	if entry.count >= l.limit {
		l.counts[key] = entry
		return false
	}
	entry.count++
	l.counts[key] = entry
	return true
}

// limiterKey memakai email sesi sebagai identitas kuota (stabil untuk
// satu user walau berganti IP/token). Fallback ke RemoteAddr hanya bila
// limiter terpasang tanpa SessionMiddleware di depannya.
func limiterKey(r *http.Request) string {
	if info, ok := SessionFromContext(r.Context()); ok && info.Email != "" {
		return "email:" + info.Email
	}
	return "ip:" + r.RemoteAddr
}

func secondsUntilUTCMidnight(now time.Time) int {
	next := now.Truncate(24 * time.Hour).Add(24 * time.Hour)
	secs := int(next.Sub(now).Seconds())
	if secs < 1 {
		return 1
	}
	return secs
}
