// Command server adalah entrypoint Gym & Nutrition Tracker backend.
//
// Alur start: muat config -> buka pool MySQL -> wiring repository/service/
// handler -> routing net/http ServeMux (pola Go 1.22) -> ListenAndServe
// dengan graceful shutdown pada SIGINT/SIGTERM.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"gymrat/internal/config"
	"gymrat/internal/handler"
	"gymrat/internal/middleware"
	repository "gymrat/internal/repository/mysql"
	"gymrat/internal/service"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "fatal:", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("muat konfigurasi: %w", err)
	}
	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{
		Level: parseLogLevel(cfg.LogLevel),
	}))

	store, err := repository.Open(context.Background(), cfg.MySQLDSN,
		cfg.DBMaxOpenConns, cfg.DBMaxIdleConns, cfg.DBConnMaxLifetime)
	if err != nil {
		return fmt.Errorf("koneksi database: %w", err)
	}
	defer func() { _ = store.DB().Close() }()

	// --- Wiring service & handler -------------------------------------------
	authSvc := service.NewAuthService(
		service.NewGoogleIDTokenValidator(cfg.GoogleClientID),
		store, cfg.AllowedEmail, cfg.SessionTTL)
	geminiSvc := service.NewGeminiService(cfg.GeminiAPIKey, cfg.GeminiModel, cfg.GeminiTimeout)

	authHandler := handler.NewAuthHandler(authSvc, logger)
	syncHandler := handler.NewSyncHandler(store, logger)
	nutritionHandler := handler.NewNutritionHandler(geminiSvc, store, logger, cfg.MaxPhotoBytes)

	// --- Routing -------------------------------------------------------------
	mux := http.NewServeMux()

	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if err := store.DB().PingContext(ctx); err != nil {
			logger.Error("health check: database tidak merespons", "error", err)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"status":"unhealthy","database":"down"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok","database":"up"}`))
	})

	// Login publik (tanpa session; justru endpoint ini yang membuat sesi).
	mux.HandleFunc("POST /api/auth/google", authHandler.Login)

	// Semua endpoint berikutnya wajib Bearer session yang valid; di dalam
	// protected mux, urutan middleware dari luar ke dalam:
	//   RequestLogger -> SessionMiddleware (sliding 7 hari)
	//   -> DailyLimiter (khusus analyze-photo) -> handler.
	protected := http.NewServeMux()
	protected.HandleFunc("POST /api/sync/push", syncHandler.Push)
	protected.HandleFunc("GET /api/sync/pull", syncHandler.Pull)

	dailyLimiter := middleware.NewDailyLimiter(cfg.GeminiDailyLimit)
	protected.Handle("POST /api/nutrition/analyze-photo",
		dailyLimiter.Handler(http.HandlerFunc(nutritionHandler.AnalyzePhoto)))

	sessionMW := middleware.NewSessionMiddleware(store, cfg.SessionTTL)
	mux.Handle("/api/", sessionMW.Handler(protected))

	// --- Server + graceful shutdown ------------------------------------------
	server := &http.Server{
		Addr:              net.JoinHostPort(cfg.Host, cfg.Port),
		Handler:           middleware.RequestLogger(logger)(mux),
		ReadTimeout:       cfg.ReadTimeout,
		WriteTimeout:      cfg.WriteTimeout,
		IdleTimeout:       cfg.IdleTimeout,
		ReadHeaderTimeout: 10 * time.Second,
	}

	signalCtx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	errCh := make(chan error, 1)
	go func() {
		logger.Info("server listening",
			"addr", server.Addr,
			"env", cfg.Env,
			"model", cfg.GeminiModel,
			"session_ttl", cfg.SessionTTL.String(),
			"gemini_daily_limit", cfg.GeminiDailyLimit,
		)
		errCh <- server.ListenAndServe()
	}()

	select {
	case err := <-errCh:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			return fmt.Errorf("server berhenti: %w", err)
		}
		return nil
	case <-signalCtx.Done():
		logger.Info("sinyal shutdown diterima, menutup server...")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdownCtx); err != nil {
			return fmt.Errorf("graceful shutdown gagal: %w", err)
		}
		logger.Info("server berhenti dengan bersih")
		return nil
	}
}

func parseLogLevel(raw string) slog.Level {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "debug":
		return slog.LevelDebug
	case "warn", "warning":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}
