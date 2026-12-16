package app

// SMTP email delivery for auth links (reset / verify / email change).
//
// Configured entirely by environment:
//   SMTP_HOST  e.g. smtp.gmail.com
//   SMTP_PORT  e.g. 587 (STARTTLS) or 465 (implicit TLS)
//   SMTP_USER  login username, e.g. the Gmail address
//   SMTP_PASS  password / app password (never logged)
//   SMTP_FROM  From header, e.g. "KudiCircle <you@gmail.com>" (defaults to SMTP_USER)
//
// If SMTP_HOST/USER/PASS are unset, the email is NOT sent and the
// link is NOT logged (auth links are bearer credentials; logs leak).
// Local development only: set KUDICIRCLE_DEV_LOG_AUTH_LINKS=1 to log
// links instead of sending. Never set that in production.

import (
	"crypto/tls"
	"fmt"
	"log"
	"net"
	"net/mail"
	"net/smtp"
	"os"
	"strconv"
	"strings"
	"time"
)

type smtpConfig struct {
	host string
	port int
	user string
	pass string
	from string
}

func smtpConfigFromEnv() (smtpConfig, bool) {
	host := strings.TrimSpace(os.Getenv("SMTP_HOST"))
	user := strings.TrimSpace(os.Getenv("SMTP_USER"))
	pass := os.Getenv("SMTP_PASS")
	if host == "" || user == "" || pass == "" {
		return smtpConfig{}, false
	}
	port := 587
	if v := strings.TrimSpace(os.Getenv("SMTP_PORT")); v != "" {
		if p, err := strconv.Atoi(v); err == nil && p > 0 && p < 65536 {
			port = p
		}
	}
	from := strings.TrimSpace(os.Getenv("SMTP_FROM"))
	if from == "" {
		from = user
	}
	return smtpConfig{host: host, port: port, user: user, pass: pass, from: from}, true
}

// devLogAuthLinks is the explicit local-dev opt-in for logging auth
// links instead of emailing them.
func devLogAuthLinks() bool {
	return strings.TrimSpace(os.Getenv("KUDICIRCLE_DEV_LOG_AUTH_LINKS")) == "1"
}

// sendAuthEmail delivers an auth link by SMTP when configured.
// Sending runs in a goroutine so a slow mail server never blocks the
// HTTP request. The link itself is never logged in production — not
// on the no-SMTP path and not on SMTP failure — because it is a
// bearer credential. Links to non-allowlisted hosts are refused
// outright (Host-header poisoning defence, covers every caller).
func sendAuthEmail(to, subject, link string) {
	if !authLinkAllowed(link) {
		log.Printf("[auth-email] refused auth link to non-allowlisted host for to=%s subject=%q (check PUBLIC_BASE_URL)", to, subject)
		return
	}
	cfg, ok := smtpConfigFromEnv()
	if !ok {
		if devLogAuthLinks() {
			log.Printf("[auth-email] DEV ONLY to=%s subject=%q link=%s", to, subject, link)
		} else {
			log.Printf("[auth-email] SMTP not configured; auth email to=%s subject=%q NOT sent (set SMTP_* env, or KUDICIRCLE_DEV_LOG_AUTH_LINKS=1 for local dev)", to, subject)
		}
		return
	}
	go func() {
		if err := sendSMTP(cfg, to, subject, link); err != nil {
			// Never log the link or password on failure. The error
			// from net/smtp does not contain either.
			if devLogAuthLinks() {
				log.Printf("[auth-email] DEV ONLY smtp send to=%s failed: %v; link=%s", to, err, link)
			} else {
				log.Printf("[auth-email] smtp send to=%s failed: %v", to, err)
			}
			return
		}
		log.Printf("[auth-email] sent to=%s subject=%q", to, subject)
	}()
}

func buildAuthMessage(from, to, subject, link string) ([]byte, error) {
	toAddr, err := mail.ParseAddress(to)
	if err != nil {
		return nil, fmt.Errorf("invalid recipient: %w", err)
	}
	fromAddr, err := mail.ParseAddress(from)
	if err != nil {
		return nil, fmt.Errorf("invalid from: %w", err)
	}
	// Strip CR/LF from header values to prevent header injection.
	clean := func(s string) string {
		return strings.NewReplacer("\r", "", "\n", "").Replace(s)
	}
	body := "Hello,\r\n\r\n" +
		"Use this link to continue:\r\n\r\n" +
		link + "\r\n\r\n" +
		"If you did not request this, you can ignore this email.\r\n\r\n" +
		"— KudiCircle by MercuReal Tech Solutions\r\nhttps://mercurealtechsolutions.gt.tc\r\n"
	msg := "From: " + clean(fromAddr.String()) + "\r\n" +
		"To: " + clean(toAddr.String()) + "\r\n" +
		"Subject: " + clean(subject) + "\r\n" +
		"Date: " + time.Now().UTC().Format(time.RFC1123Z) + "\r\n" +
		"MIME-Version: 1.0\r\n" +
		"Content-Type: text/plain; charset=UTF-8\r\n" +
		"\r\n" + body
	return []byte(msg), nil
}

// smtpConfigured reports whether SMTP env is fully set (used by the
// digest settings UI so users know whether email can actually go out).
func smtpConfigured() bool {
	_, ok := smtpConfigFromEnv()
	return ok
}

// buildPlainMessage builds a plain-text email with an arbitrary body
// (digests, login alerts). Extra headers are allow-listed to
// List-Unsubscribe* so callers cannot inject arbitrary headers; all
// header values are CR/LF-stripped.
func buildPlainMessage(from, to, subject, body string, extra map[string]string) ([]byte, error) {
	toAddr, err := mail.ParseAddress(to)
	if err != nil {
		return nil, fmt.Errorf("invalid recipient: %w", err)
	}
	fromAddr, err := mail.ParseAddress(from)
	if err != nil {
		return nil, fmt.Errorf("invalid from: %w", err)
	}
	clean := func(s string) string {
		return strings.NewReplacer("\r", "", "\n", "").Replace(s)
	}
	var b strings.Builder
	b.WriteString("From: " + clean(fromAddr.String()) + "\r\n")
	b.WriteString("To: " + clean(toAddr.String()) + "\r\n")
	b.WriteString("Subject: " + clean(subject) + "\r\n")
	b.WriteString("Date: " + time.Now().UTC().Format(time.RFC1123Z) + "\r\n")
	for _, key := range []string{"List-Unsubscribe", "List-Unsubscribe-Post"} {
		if v := strings.TrimSpace(extra[key]); v != "" {
			b.WriteString(key + ": " + clean(v) + "\r\n")
		}
	}
	b.WriteString("MIME-Version: 1.0\r\n")
	b.WriteString("Content-Type: text/plain; charset=UTF-8\r\n")
	b.WriteString("\r\n")
	b.WriteString(strings.ReplaceAll(strings.ReplaceAll(body, "\r\n", "\n"), "\n", "\r\n"))
	b.WriteString("\r\n— KudiCircle by MercuReal Tech Solutions\r\nhttps://mercurealtechsolutions.gt.tc\r\n")
	if !strings.HasSuffix(body, "\n") {
		b.WriteString("\r\n")
	}
	return []byte(b.String()), nil
}

// sendPlainEmail sends one plain-text email synchronously via SMTP.
// sent=false (err=nil) means SMTP is not configured: nothing was sent
// and the caller decides whether to log/skip. Unlike sendAuthEmail it
// never logs the body (digests/alerts contain personal activity).
func sendPlainEmail(to, subject, body string, extra map[string]string) (sent bool, err error) {
	cfg, ok := smtpConfigFromEnv()
	if !ok {
		return false, nil
	}
	msg, err := buildPlainMessage(cfg.from, to, subject, body, extra)
	if err != nil {
		return false, err
	}
	if err := sendSMTPMessage(cfg, to, msg); err != nil {
		return false, err
	}
	return true, nil
}

func sendSMTP(cfg smtpConfig, to, subject, link string) error {
	msg, err := buildAuthMessage(cfg.from, to, subject, link)
	if err != nil {
		return err
	}
	return sendSMTPMessage(cfg, to, msg)
}

func sendSMTPMessage(cfg smtpConfig, to string, msg []byte) error {
	fromAddr, err := mail.ParseAddress(cfg.from)
	if err != nil {
		return err
	}
	toAddr, err := mail.ParseAddress(to)
	if err != nil {
		return err
	}
	addr := net.JoinHostPort(cfg.host, strconv.Itoa(cfg.port))
	dialer := &net.Dialer{Timeout: 15 * time.Second}

	var conn net.Conn
	if cfg.port == 465 {
		// Implicit TLS.
		conn, err = tls.DialWithDialer(dialer, "tcp", addr,
			&tls.Config{ServerName: cfg.host, MinVersion: tls.VersionTLS12})
	} else {
		conn, err = dialer.Dial("tcp", addr)
	}
	if err != nil {
		return fmt.Errorf("dial %s: %w", addr, err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(30 * time.Second))

	client, err := smtp.NewClient(conn, cfg.host)
	if err != nil {
		return err
	}
	defer client.Close()

	if cfg.port != 465 {
		if ok, _ := client.Extension("STARTTLS"); ok {
			if err := client.StartTLS(&tls.Config{ServerName: cfg.host, MinVersion: tls.VersionTLS12}); err != nil {
				return fmt.Errorf("starttls: %w", err)
			}
		} else {
			return fmt.Errorf("server %s does not offer STARTTLS; refusing to send credentials in plaintext", cfg.host)
		}
	}
	if err := client.Auth(smtp.PlainAuth("", cfg.user, cfg.pass, cfg.host)); err != nil {
		return fmt.Errorf("smtp auth: %w", err)
	}
	if err := client.Mail(fromAddr.Address); err != nil {
		return err
	}
	if err := client.Rcpt(toAddr.Address); err != nil {
		return err
	}
	w, err := client.Data()
	if err != nil {
		return err
	}
	if _, err := w.Write(msg); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	return client.Quit()
}
