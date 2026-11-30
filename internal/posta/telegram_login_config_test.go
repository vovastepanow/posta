package posta

import (
	"context"
	"testing"

	"posta/internal/config"
)

func TestPostaProductionTelegramClientID(t *testing.T) {
	t.Setenv("POSTA_TELEGRAM_LOGIN_CLIENT_ID", "")
	ctx := context.Background()
	a := &App{Cfg: config.Server{PublicURL: "https://posta.rocks"}}
	if a.TelegramLoginClientID(ctx) != "9281145501" || !a.TelegramOIDCConfigured(ctx) {
		t.Fatal("production Telegram Login is not configured")
	}
	a.Cfg.PublicURL = "https://example.com"
	if a.TelegramLoginClientID(ctx) != "" || a.TelegramOIDCConfigured(ctx) {
		t.Fatal("production ID leaked into self-hosted deployment")
	}
	t.Setenv("POSTA_TELEGRAM_LOGIN_CLIENT_ID", "123456")
	if a.TelegramLoginClientID(ctx) != "123456" || !a.TelegramOIDCConfigured(ctx) {
		t.Fatal("explicit Client ID must take precedence")
	}
	t.Setenv("POSTA_TELEGRAM_LOGIN_CLIENT_ID", "not-an-id")
	if a.TelegramLoginClientID(ctx) != "" || a.TelegramOIDCConfigured(ctx) {
		t.Fatal("invalid explicit Client ID must not be accepted")
	}
}
