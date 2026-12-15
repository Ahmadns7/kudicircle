package app

import (
	"strings"
	"testing"
)

func TestSMTPConfigFromEnv(t *testing.T) {
	t.Setenv("SMTP_HOST", "")
	t.Setenv("SMTP_USER", "")
	t.Setenv("SMTP_PASS", "")
	if _, ok := smtpConfigFromEnv(); ok {
		t.Fatal("expected unconfigured when env unset")
	}
	t.Setenv("SMTP_HOST", "smtp.gmail.com")
	t.Setenv("SMTP_USER", "me@gmail.com")
	t.Setenv("SMTP_PASS", "app-password")
	t.Setenv("SMTP_PORT", "")
	t.Setenv("SMTP_FROM", "")
	cfg, ok := smtpConfigFromEnv()
	if !ok || cfg.port != 587 || cfg.from != "me@gmail.com" {
		t.Fatalf("unexpected cfg: %+v ok=%v", cfg, ok)
	}
	t.Setenv("SMTP_PORT", "465")
	t.Setenv("SMTP_FROM", "KudiCircle <me@gmail.com>")
	cfg, _ = smtpConfigFromEnv()
	if cfg.port != 465 || cfg.from != "KudiCircle <me@gmail.com>" {
		t.Fatalf("unexpected cfg: %+v", cfg)
	}
}

func TestBuildAuthMessage(t *testing.T) {
	msg, err := buildAuthMessage("KudiCircle <me@gmail.com>", "user@example.com",
		"Reset your KudiCircle password", "https://kudicircle.duckdns.org/?reset=abc")
	if err != nil {
		t.Fatal(err)
	}
	s := string(msg)
	for _, want := range []string{"From: \"KudiCircle\" <me@gmail.com>", "To: <user@example.com>",
		"Subject: Reset your KudiCircle password", "MIME-Version: 1.0",
		"https://kudicircle.duckdns.org/?reset=abc"} {
		if !strings.Contains(s, want) {
			t.Errorf("message missing %q\n%s", want, s)
		}
	}
	if _, err := buildAuthMessage("me@gmail.com", "not-an-email", "x", "y"); err == nil {
		t.Fatal("expected error for invalid recipient")
	}
	// Header injection via subject must be stripped.
	msg, _ = buildAuthMessage("me@gmail.com", "u@example.com", "Hi\r\nBcc: evil@example.com", "link")
	if strings.Contains(string(msg), "\r\nBcc:") {
		t.Fatal("header injection not stripped")
	}
}
