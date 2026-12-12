package commercial

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"milobid-web/internal/service/secret"
)

func TestCommercialEnums(t *testing.T) {
	if got, ok := NormalizeAssistServiceType("TurnKey"); !ok || got != ServiceTypeTurnkey {
		t.Fatalf("expected turnkey, got %q %v", got, ok)
	}
	if _, ok := NormalizeAssistServiceType("invalid"); ok {
		t.Fatalf("expected invalid service type rejected")
	}

	for _, status := range []string{"pending", "assigned", "in_progress", "delivered", "closed"} {
		if got, ok := NormalizeAssistOrderStatus(strings.ToUpper(status)); !ok || got != status {
			t.Fatalf("expected status %q normalized, got %q %v", status, got, ok)
		}
	}
	if _, ok := NormalizeAssistOrderStatus("bad_state"); ok {
		t.Fatalf("expected invalid status rejected")
	}
}

func TestDeliveryTokenSignVerify(t *testing.T) {
	svc := NewService(nil, nil, nil, nil, "https://bid.example.com", "unit-test-secret", nil)
	token := svc.SignDeliveryToken("tenant-1", "asset-99", time.Now().Add(time.Hour))

	tid, aid, err := svc.VerifyDeliveryToken(token)
	if err != nil {
		t.Fatalf("VerifyDeliveryToken failed: %v", err)
	}
	if tid != "tenant-1" || aid != "asset-99" {
		t.Fatalf("unexpected decoded fields: %s %s", tid, aid)
	}

	// Tampered token fails
	tampered := token[:len(token)-2] + "aa"
	if _, _, err := svc.VerifyDeliveryToken(tampered); err == nil {
		t.Fatalf("expected tampered token rejected")
	}

	// Expired token fails
	expired := svc.SignDeliveryToken("tenant-1", "asset-99", time.Now().Add(-time.Minute))
	if _, _, err := svc.VerifyDeliveryToken(expired); err == nil {
		t.Fatalf("expected expired token rejected")
	}
}

func TestBuildMIMEMessageWithAndWithoutAttachment(t *testing.T) {
	cfg := SMTPConfig{
		Host:      "smtp.example.com",
		Port:      465,
		FromEmail: "noreply@example.com",
		FromName:  "MiloBid 交付助手",
		UseTLS:    true,
	}

	rawAttach := BuildMIMEMessage(cfg, EmailMessage{
		To:             "user@example.com",
		Subject:        "投标文件成品",
		TextBody:       "请查收附件",
		HTMLBody:       "<p>请查收附件</p>",
		AttachmentName: "投标文件.docx",
		AttachmentData: []byte("PK-docx-payload"),
	})
	if !bytes.Contains(rawAttach, []byte("multipart/mixed")) || !bytes.Contains(rawAttach, []byte("attachment")) {
		t.Fatalf("expected multipart/mixed MIME message with attachment")
	}

	rawLink := BuildMIMEMessage(cfg, EmailMessage{
		To:       "user@example.com",
		Subject:  "大文件下载链接",
		TextBody: "下载链接: https://bid.example.com/api/commercial/delivery/abc",
		HTMLBody: "<p>点击下载</p>",
	})
	if !bytes.Contains(rawLink, []byte("multipart/alternative")) || bytes.Contains(rawLink, []byte("multipart/mixed")) {
		t.Fatalf("expected multipart/alternative MIME message without attachment")
	}
}

func TestSMTPConfigEncryptMaskRoundTrip(t *testing.T) {
	cipher, err := secret.NewCipher("0123456789abcdef0123456789abcdef")
	if err != nil {
		t.Fatalf("NewCipher failed: %v", err)
	}
	svc := NewService(nil, cipher, nil, nil, "", "secret", nil)
	rawCfg, _ := json.Marshal(SMTPConfig{
		Host:      "smtp.exmail.qq.com",
		Port:      465,
		Username:  "bid@example.com",
		Password:  "super-secret-smtp-token-1234",
		FromEmail: "bid@example.com",
		FromName:  "MiloBid",
		UseTLS:    true,
	})
	enc, err := cipher.Encrypt(string(rawCfg))
	if err != nil {
		t.Fatalf("Encrypt failed: %v", err)
	}
	if bytes.Contains(enc, []byte("super-secret-smtp-token-1234")) {
		t.Fatalf("encrypted SMTP payload leaked plaintext password")
	}
	view := svc.smtpViewFromEncrypted(enc, time.Now())
	if !view.Configured || !view.HasPassword {
		t.Fatalf("expected SMTP view configured with password, got %+v", view)
	}
	if strings.Contains(view.MaskedPassword, "super-secret-smtp-token-1234") || view.MaskedPassword == "" {
		t.Fatalf("expected masked password without raw secret, got %q", view.MaskedPassword)
	}
	decrypted, ok := svc.decryptSMTPConfig(enc)
	if !ok || decrypted.Password != "super-secret-smtp-token-1234" {
		t.Fatalf("decryptSMTPConfig mismatch: ok=%v cfg=%+v", ok, decrypted)
	}
}
