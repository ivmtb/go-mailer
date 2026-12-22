// Command go-mailer is a small self-hosted transactional email service:
// SMTP submission + HTTP API, DKIM signing, queue with retries, and an
// admin UI, all in one binary.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/emersion/go-smtp"

	"go-mailer/internal/config"
	"go-mailer/internal/mailer"
	"go-mailer/internal/security"
	"go-mailer/internal/smtpd"
	"go-mailer/internal/store"
	"go-mailer/internal/tlsconf"
	"go-mailer/internal/web"
)

var version = "dev"

func main() {
	if len(os.Args) > 1 && os.Args[1] == "healthcheck" {
		os.Exit(healthcheck())
	}

	level := slog.LevelInfo
	if strings.EqualFold(os.Getenv("LOG_LEVEL"), "debug") {
		level = slog.LevelDebug
	}
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: level})))

	if err := run(); err != nil {
		slog.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	slog.Info("starting go-mailer", "version", version, "hostname", cfg.MailHostname, "delivery", cfg.DeliveryMode)

	st, err := store.Open(cfg.DataDir)
	if err != nil {
		return err
	}
	defer st.Close()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	lim := security.NewLimiter()
	guard := security.NewGuard(st, lim, cfg.AuthFailBanCount, cfg.AuthFailBanPeriod)
	svc := mailer.New(cfg, st, lim)

	tp, err := tlsconf.New(cfg)
	if err != nil {
		return err
	}

	webSrv, err := web.New(cfg, st, svc, guard, lim, tp.Mode)
	if err != nil {
		return err
	}
	httpSrv := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           webSrv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       60 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	submission, smtps := smtpd.Servers(cfg, svc, guard, tp.TLSConfig())

	errc := make(chan error, 3)
	go func() {
		slog.Info("HTTP listening", "addr", cfg.HTTPAddr)
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errc <- fmt.Errorf("http: %w", err)
		}
	}()
	go func() {
		slog.Info("SMTP submission listening (STARTTLS)", "addr", cfg.SMTPAddr)
		if err := submission.ListenAndServe(); err != nil && !errors.Is(err, smtp.ErrServerClosed) {
			errc <- fmt.Errorf("smtp: %w", err)
		}
	}()
	if smtps != nil {
		go func() {
			slog.Info("SMTP submission listening (implicit TLS)", "addr", cfg.SMTPSAddr)
			if err := smtps.ListenAndServeTLS(); err != nil && !errors.Is(err, smtp.ErrServerClosed) {
				errc <- fmt.Errorf("smtps: %w", err)
			}
		}()
	}

	svc.RunWorkers(ctx)

	select {
	case <-ctx.Done():
		slog.Info("shutting down")
	case err := <-errc:
		return err
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	_ = httpSrv.Shutdown(shutdownCtx)
	_ = submission.Shutdown(shutdownCtx)
	if smtps != nil {
		_ = smtps.Shutdown(shutdownCtx)
	}
	return nil
}

// healthcheck is used by the Docker HEALTHCHECK (no curl/wget needed).
func healthcheck() int {
	addr := os.Getenv("HTTP_ADDR")
	if addr == "" {
		addr = ":8080"
	}
	if strings.HasPrefix(addr, ":") {
		addr = "127.0.0.1" + addr
	}
	c := &http.Client{Timeout: 3 * time.Second}
	resp, err := c.Get("http://" + addr + "/healthz")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 1
	}
	return 0
}
