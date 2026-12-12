package commercial

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net"
	"net/mail"
	"net/smtp"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"milobid-web/internal/http/httpx"
	"milobid-web/internal/service/artifact"
	"milobid-web/internal/service/secret"
	"milobid-web/internal/service/settings"
	"milobid-web/internal/store"
)

type smtpSender struct{}

func (smtpSender) Send(ctx context.Context, cfg SMTPConfig, msg EmailMessage) error {
	addr := net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port))
	dialer := &net.Dialer{Timeout: 15 * time.Second}

	var conn net.Conn
	var err error
	useImplicitTLS := cfg.Port == 465
	if useImplicitTLS {
		tlsDialer := &tls.Dialer{
			NetDialer: dialer,
			Config:    &tls.Config{ServerName: cfg.Host, MinVersion: tls.VersionTLS12},
		}
		conn, err = tlsDialer.DialContext(ctx, "tcp", addr)
	} else {
		conn, err = dialer.DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		return fmt.Errorf("连接 SMTP 服务器失败: %w", err)
	}
	defer conn.Close()

	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	} else {
		_ = conn.SetDeadline(time.Now().Add(45 * time.Second))
	}

	client, err := smtp.NewClient(conn, cfg.Host)
	if err != nil {
		return fmt.Errorf("建立 SMTP 会话失败: %w", err)
	}
	defer func() { _ = client.Close() }()

	if !useImplicitTLS && cfg.UseTLS {
		if ok, _ := client.Extension("STARTTLS"); ok {
			if err := client.StartTLS(&tls.Config{ServerName: cfg.Host, MinVersion: tls.VersionTLS12}); err != nil {
				return fmt.Errorf("SMTP STARTTLS 握手失败: %w", err)
			}
		}
	}

	if cfg.Username != "" && cfg.Password != "" {
		auth := smtp.PlainAuth("", cfg.Username, cfg.Password, cfg.Host)
		if err := client.Auth(auth); err != nil {
			return fmt.Errorf("SMTP 认证失败: %w", err)
		}
	}

	if err := client.Mail(cfg.FromEmail); err != nil {
		return fmt.Errorf("SMTP 发件人设置失败: %w", err)
	}
	if err := client.Rcpt(msg.To); err != nil {
		return fmt.Errorf("SMTP 收件人被拒: %w", err)
	}
	w, err := client.Data()
	if err != nil {
		return fmt.Errorf("SMTP 发送邮件体失败: %w", err)
	}
	rawMsg := BuildMIMEMessage(cfg, msg)
	if _, err := w.Write(rawMsg); err != nil {
		_ = w.Close()
		return fmt.Errorf("写入 SMTP 数据失败: %w", err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("提交 SMTP 邮件失败: %w", err)
	}
	return client.Quit()
}

// BuildMIMEMessage 构造符合 RFC 5322/2045 的多段 MIME 邮件报文（支持文本/HTML 与附件）。
func BuildMIMEMessage(cfg SMTPConfig, msg EmailMessage) []byte {
	var buf bytes.Buffer
	fromHeader := cfg.FromEmail
	if strings.TrimSpace(cfg.FromName) != "" {
		fromHeader = (&mail.Address{Name: cfg.FromName, Address: cfg.FromEmail}).String()
	}
	subject := mime.QEncoding.Encode("utf-8", msg.Subject)

	buf.WriteString("From: " + fromHeader + "\r\n")
	buf.WriteString("To: " + msg.To + "\r\n")
	buf.WriteString("Subject: " + subject + "\r\n")
	buf.WriteString("Date: " + time.Now().UTC().Format(time.RFC1123Z) + "\r\n")
	buf.WriteString("MIME-Version: 1.0\r\n")

	if len(msg.AttachmentData) > 0 && msg.AttachmentName != "" {
		mixedBoundary := fmt.Sprintf("=_Mixed_%d", time.Now().UnixNano())
		altBoundary := fmt.Sprintf("=_Alt_%d", time.Now().UnixNano()+1)
		buf.WriteString(fmt.Sprintf("Content-Type: multipart/mixed; boundary=%q\r\n\r\n", mixedBoundary))

		buf.WriteString("--" + mixedBoundary + "\r\n")
		buf.WriteString(fmt.Sprintf("Content-Type: multipart/alternative; boundary=%q\r\n\r\n", altBoundary))
		writeAlternativeParts(&buf, altBoundary, msg.TextBody, msg.HTMLBody)

		mimeType := msg.AttachmentMIME
		if mimeType == "" {
			mimeType = "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
		}
		encodedName := mime.QEncoding.Encode("utf-8", msg.AttachmentName)
		buf.WriteString("--" + mixedBoundary + "\r\n")
		buf.WriteString(fmt.Sprintf("Content-Type: %s; name=%q\r\n", mimeType, encodedName))
		buf.WriteString("Content-Transfer-Encoding: base64\r\n")
		buf.WriteString(fmt.Sprintf("Content-Disposition: attachment; filename=%q\r\n\r\n", encodedName))
		writeBase64Lines(&buf, msg.AttachmentData)
		buf.WriteString("--" + mixedBoundary + "--\r\n")
		return buf.Bytes()
	}

	altBoundary := fmt.Sprintf("=_Alt_%d", time.Now().UnixNano())
	buf.WriteString(fmt.Sprintf("Content-Type: multipart/alternative; boundary=%q\r\n\r\n", altBoundary))
	writeAlternativeParts(&buf, altBoundary, msg.TextBody, msg.HTMLBody)
	return buf.Bytes()
}

func writeAlternativeParts(buf *bytes.Buffer, boundary, textBody, htmlBody string) {
	if strings.TrimSpace(textBody) != "" {
		buf.WriteString("--" + boundary + "\r\n")
		buf.WriteString("Content-Type: text/plain; charset=UTF-8\r\n")
		buf.WriteString("Content-Transfer-Encoding: base64\r\n\r\n")
		writeBase64Lines(buf, []byte(textBody))
	}
	if strings.TrimSpace(htmlBody) != "" {
		buf.WriteString("--" + boundary + "\r\n")
		buf.WriteString("Content-Type: text/html; charset=UTF-8\r\n")
		buf.WriteString("Content-Transfer-Encoding: base64\r\n\r\n")
		writeBase64Lines(buf, []byte(htmlBody))
	}
	buf.WriteString("--" + boundary + "--\r\n")
}

func writeBase64Lines(buf *bytes.Buffer, raw []byte) {
	encoded := base64.StdEncoding.EncodeToString(raw)
	for i := 0; i < len(encoded); i += 76 {
		end := i + 76
		if end > len(encoded) {
			end = len(encoded)
		}
		buf.WriteString(encoded[i:end] + "\r\n")
	}
}

// GetSMTPView 返回脱敏后的 SMTP 配置视图（不含明文密码）。
func (s *Service) GetSMTPView(ctx context.Context, tenantID string) (SMTPConfigView, error) {
	tid, err := uuid.Parse(strings.TrimSpace(tenantID))
	if err != nil {
		return SMTPConfigView{}, httpx.BadRequest("租户标识非法")
	}
	row, err := s.q.EnsureTenantCommercialConfig(ctx, tid)
	if err != nil {
		return SMTPConfigView{}, err
	}
	return s.smtpViewFromEncrypted(row.SmtpConfigEnc, row.UpdatedAt), nil
}

// SaveSMTPConfig 校验并加密保存租户的 SMTP 发信参数。
func (s *Service) SaveSMTPConfig(ctx context.Context, tenantID string, req SaveSMTPRequest) (SMTPConfigView, error) {
	tid, err := uuid.Parse(strings.TrimSpace(tenantID))
	if err != nil {
		return SMTPConfigView{}, httpx.BadRequest("租户标识非法")
	}
	row, err := s.q.EnsureTenantCommercialConfig(ctx, tid)
	if err != nil {
		return SMTPConfigView{}, err
	}
	existing, _ := s.decryptSMTPConfig(row.SmtpConfigEnc)

	host := strings.TrimSpace(req.Host)
	port := req.Port
	if port <= 0 {
		if existing.Port > 0 {
			port = existing.Port
		} else {
			port = 465
		}
	}
	if port < 1 || port > 65535 {
		return SMTPConfigView{}, httpx.BadRequest("SMTP 端口必须在 1 至 65535 之间")
	}
	fromEmail := strings.TrimSpace(req.FromEmail)
	if host == "" {
		return SMTPConfigView{}, httpx.BadRequest("请填写 SMTP 服务器地址")
	}
	if fromEmail == "" {
		fromEmail = strings.TrimSpace(req.Username)
	}
	if _, err := mail.ParseAddress(fromEmail); err != nil {
		return SMTPConfigView{}, httpx.BadRequest("发件人邮箱格式无效")
	}

	password := existing.Password
	switch {
	case req.ClearPassword:
		password = ""
	case req.Password != "" && req.Password != settings.TextKeyPlaceholder:
		password = req.Password
	}

	useTLS := existing.UseTLS
	if req.UseTLS != nil {
		useTLS = *req.UseTLS
	} else if len(row.SmtpConfigEnc) == 0 {
		useTLS = port == 465 || port == 587
	}

	cfg := SMTPConfig{
		Host:      host,
		Port:      port,
		Username:  strings.TrimSpace(req.Username),
		Password:  password,
		FromEmail: fromEmail,
		FromName:  strings.TrimSpace(req.FromName),
		UseTLS:    useTLS,
	}
	rawJSON, err := json.Marshal(cfg)
	if err != nil {
		return SMTPConfigView{}, err
	}
	enc, err := s.cipher.Encrypt(string(rawJSON))
	if err != nil {
		return SMTPConfigView{}, fmt.Errorf("加密保存 SMTP 配置失败: %w", err)
	}
	updated, err := s.q.UpsertTenantSMTPConfigEnc(ctx, tid, enc)
	if err != nil {
		return SMTPConfigView{}, err
	}
	return s.smtpViewFromEncrypted(updated.SmtpConfigEnc, updated.UpdatedAt), nil
}

// TestSMTP 使用已保存的 SMTP 配置发送测试邮件（管理员）。
func (s *Service) TestSMTP(ctx context.Context, tenantID, recipientEmail string) error {
	addr, err := mail.ParseAddress(strings.TrimSpace(recipientEmail))
	if err != nil {
		return httpx.BadRequest("收件人邮箱格式无效")
	}
	tid, err := uuid.Parse(strings.TrimSpace(tenantID))
	if err != nil {
		return httpx.BadRequest("租户标识非法")
	}
	row, err := s.q.EnsureTenantCommercialConfig(ctx, tid)
	if err != nil {
		return err
	}
	cfg, ok := s.decryptSMTPConfig(row.SmtpConfigEnc)
	if !ok || cfg.Host == "" || cfg.FromEmail == "" {
		return httpx.Fail(nil, "SMTP_NOT_CONFIGURED", "尚未完成 SMTP 发信参数配置，请先保存有效配置")
	}

	msg := EmailMessage{
		To:       addr.Address,
		Subject:  "MiloBid 标书系统 · SMTP 发信测试",
		TextBody: fmt.Sprintf("您好，这是一封来自 MiloBid 的 SMTP 连通性测试邮件（发件地址：%s，服务器：%s:%d）。收到此邮件说明成品邮件交付通道已就绪。", cfg.FromEmail, cfg.Host, cfg.Port),
		HTMLBody: fmt.Sprintf("<p>您好，这是一封来自 <strong>MiloBid</strong> 的 SMTP 连通性测试邮件。</p><p>发件地址：%s<br/>服务器：%s:%d</p><p>收到此邮件说明成品邮件交付通道已就绪。</p>", cfg.FromEmail, cfg.Host, cfg.Port),
	}
	return s.sender.Send(ctx, cfg, msg)
}

// DeliverProjectExportEmail 将项目最新（或指定）导出的 DOCX 发送到目标邮箱（小文件直附，大文件附签名下载链接），并写入 email_delivery_logs。
func (s *Service) DeliverProjectExportEmail(ctx context.Context, tenantID, projectID string, req DeliverEmailRequest) (*DeliverEmailResult, error) {
	tid, err := uuid.Parse(strings.TrimSpace(tenantID))
	if err != nil {
		return nil, httpx.BadRequest("租户标识非法")
	}
	targetProject := strings.TrimSpace(req.ProjectID)
	if targetProject == "" {
		targetProject = strings.TrimSpace(projectID)
	}
	pid, err := uuid.Parse(targetProject)
	if err != nil {
		return nil, httpx.BadRequest("请先选择或打开一个标书项目")
	}
	if err := s.ensureProjectOwned(ctx, tid, pid); err != nil {
		return nil, err
	}

	parsedRecipient, err := mail.ParseAddress(strings.TrimSpace(req.RecipientEmail))
	if err != nil {
		return nil, httpx.BadRequest("请输入有效的接收邮箱地址")
	}
	recipient := parsedRecipient.Address

	unlocked, _, err := s.IsProjectExportUnlocked(ctx, tenantID, targetProject)
	if err != nil {
		return nil, err
	}
	if !unlocked {
		return nil, httpx.Fail(nil, "EXPORT_LOCKED", "当前项目尚未解锁完整版导出，请先消耗额度解锁后再发送成品至邮箱")
	}

	row, err := s.q.EnsureTenantCommercialConfig(ctx, tid)
	if err != nil {
		return nil, err
	}
	smtpCfg, ok := s.decryptSMTPConfig(row.SmtpConfigEnc)
	if !ok || smtpCfg.Host == "" || smtpCfg.FromEmail == "" {
		return nil, httpx.Fail(nil, "SMTP_NOT_CONFIGURED", "工作区尚未配置 SMTP 邮件服务器，请联系管理员在「设置 → 服务工单」中配置后再试")
	}

	asset, data, err := s.loadTargetExportAsset(ctx, tenantID, targetProject, req.AssetID)
	if err != nil {
		return nil, err
	}
	assetUUID, _ := uuid.Parse(asset.ID)

	logRow, err := s.q.CreateEmailDeliveryLog(ctx, tid, pid, &assetUUID, recipient, "queued", "")
	if err != nil {
		return nil, err
	}

	projectName := s.lookupProjectName(ctx, tid, pid)
	if projectName == "" {
		projectName = "投标文件"
	}

	deliveryMode := "attachment"
	downloadURL := ""
	msg := EmailMessage{
		To:      recipient,
		Subject: fmt.Sprintf("【成品交付】%s - %s", projectName, asset.Name),
	}

	if int64(len(data)) > s.maxAttachSize || len(data) == 0 {
		deliveryMode = "link"
		token := s.SignDeliveryToken(tenantID, asset.ID, time.Now().Add(DeliveryLinkTTLHours*time.Hour))
		path := "/api/commercial/delivery/" + token
		if s.publicBaseURL != "" {
			downloadURL = s.publicBaseURL + path
		} else {
			downloadURL = path
		}
		sizeMB := float64(asset.SizeBytes) / (1024 * 1024)
		msg.TextBody = fmt.Sprintf("您好，项目「%s」的最新导出成品《%s》（大小约 %.2f MB）已生成。\n由于文件较大，已为您生成有效期 %d 小时的专属下载链接：\n%s\n", projectName, asset.Name, sizeMB, DeliveryLinkTTLHours, downloadURL)
		msg.HTMLBody = fmt.Sprintf("<p>您好，项目「<strong>%s</strong>」的最新导出成品《%s》（约 %.2f MB）已生成。</p><p>由于文件体积超过附件直传阈值，请通过下方链接下载（%d 小时内有效）：</p><p><a href=\"%s\">%s</a></p>", projectName, asset.Name, sizeMB, DeliveryLinkTTLHours, downloadURL, downloadURL)
	} else {
		msg.AttachmentName = asset.Name
		msg.AttachmentMIME = asset.MimeType
		msg.AttachmentData = data
		msg.TextBody = fmt.Sprintf("您好，附件为您查收的项目「%s」最新导出标书成品《%s》。\n感谢使用 MiloBid。", projectName, asset.Name)
		msg.HTMLBody = fmt.Sprintf("<p>您好，附件为项目「<strong>%s</strong>」的最新导出标书成品《%s》，请查收并核对版式与目录页码。</p>", projectName, asset.Name)
	}

	sendErr := s.sender.Send(ctx, smtpCfg, msg)
	if sendErr != nil {
		updatedLog, _ := s.q.UpdateEmailDeliveryLogStatus(ctx, tid, logRow.ID, "failed", truncateErrMsg(sendErr.Error()), nil)
		_ = updatedLog
		return nil, httpx.Fail(nil, "EMAIL_DELIVERY_FAILED", fmt.Sprintf("邮件发送失败: %v", sendErr))
	}

	sentAt := time.Now().UTC()
	updatedLog, err := s.q.UpdateEmailDeliveryLogStatus(ctx, tid, logRow.ID, "sent", "", &sentAt)
	if err != nil {
		updatedLog = logRow
		updatedLog.Status = "sent"
		updatedLog.SentAt = &sentAt
	}

	notice := fmt.Sprintf("已将《%s》作为邮件附件发送至 %s", asset.Name, recipient)
	if deliveryMode == "link" {
		notice = fmt.Sprintf("成品文件较大，已将带有效期（%d 小时）的专属下载链接发送至 %s", DeliveryLinkTTLHours, recipient)
	}

	return &DeliverEmailResult{
		Log:                 toEmailDeliveryLogView(updatedLog),
		DeliveryMode:        deliveryMode,
		AssetID:             asset.ID,
		AssetName:           asset.Name,
		AttachmentSizeBytes: asset.SizeBytes,
		DownloadURL:         downloadURL,
		Message:             notice,
	}, nil
}

// ListEmailDeliveryLogs 查询最近邮件交付记录。
func (s *Service) ListEmailDeliveryLogs(ctx context.Context, tenantID, projectID string) ([]EmailDeliveryLogView, error) {
	tid, err := uuid.Parse(strings.TrimSpace(tenantID))
	if err != nil {
		return nil, httpx.BadRequest("租户标识非法")
	}
	var pidPtr *uuid.UUID
	if trimmed := strings.TrimSpace(projectID); trimmed != "" {
		pid, perr := uuid.Parse(trimmed)
		if perr != nil {
			return nil, httpx.BadRequest("项目标识非法")
		}
		pidPtr = &pid
	}
	rows, err := s.q.ListEmailDeliveryLogs(ctx, tid, pidPtr, 30)
	if err != nil {
		return nil, err
	}
	out := make([]EmailDeliveryLogView, 0, len(rows))
	for _, r := range rows {
		out = append(out, toEmailDeliveryLogView(r))
	}
	return out, nil
}

// SignDeliveryToken 生成带过期时间和 HMAC-SHA256 签名的邮件大文件下载令牌。
func (s *Service) SignDeliveryToken(tenantID, assetID string, expiresAt time.Time) string {
	payload := fmt.Sprintf("%s.%s.%d", tenantID, assetID, expiresAt.Unix())
	encPayload := base64.RawURLEncoding.EncodeToString([]byte(payload))
	mac := s.computeMAC(encPayload)
	return encPayload + "." + base64.RawURLEncoding.EncodeToString(mac)
}

// VerifyDeliveryToken 验签并解析邮件大文件下载令牌。
func (s *Service) VerifyDeliveryToken(token string) (tenantID, assetID string, err error) {
	parts := strings.Split(strings.TrimSpace(token), ".")
	if len(parts) != 2 {
		return "", "", errors.New("下载链接格式无效")
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil || len(sig) == 0 {
		return "", "", errors.New("下载链接签名无效")
	}
	expected := s.computeMAC(parts[0])
	if !hmac.Equal(sig, expected) {
		return "", "", errors.New("下载链接签名校验未通过")
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return "", "", errors.New("下载链接负载无效")
	}
	fields := strings.Split(string(raw), ".")
	if len(fields) != 3 {
		return "", "", errors.New("下载链接负载格式错误")
	}
	expUnix, err := strconv.ParseInt(fields[2], 10, 64)
	if err != nil || time.Now().Unix() > expUnix {
		return "", "", errors.New("下载链接已过期，请重新在系统内发送")
	}
	return fields[0], fields[1], nil
}

// OpenDeliveryAsset 通过邮件签名链接打开成品文件。
func (s *Service) OpenDeliveryAsset(ctx context.Context, token string) (io.ReadCloser, *artifact.Asset, error) {
	if s.artifacts == nil {
		return nil, nil, httpx.Fail(nil, "EXPORT_UNAVAILABLE", "资产服务尚未就绪")
	}
	tenantID, assetID, err := s.VerifyDeliveryToken(token)
	if err != nil {
		return nil, nil, httpx.Fail(nil, "INVALID_DELIVERY_LINK", err.Error())
	}
	rc, asset, err := s.artifacts.GetByID(ctx, tenantID, assetID)
	if err != nil {
		if errors.Is(err, artifact.ErrAssetNotFound) {
			return nil, nil, httpx.NotFound("导出成品不存在或已清理")
		}
		return nil, nil, err
	}
	if asset.Kind != artifact.KindExport {
		_ = rc.Close()
		return nil, nil, httpx.NotFound("无效的成品文件")
	}
	unlocked, _, uerr := s.IsProjectExportUnlocked(ctx, tenantID, asset.Scope.ProjectID)
	if uerr == nil && !unlocked {
		_ = rc.Close()
		return nil, nil, httpx.Fail(nil, "EXPORT_LOCKED", "该项目尚未解锁完整版导出")
	}
	return rc, asset, nil
}

func (s *Service) computeMAC(encPayload string) []byte {
	key := s.signingSecret
	if len(key) == 0 {
		key = []byte("milobid-commercial-delivery-fallback")
	}
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(encPayload))
	return mac.Sum(nil)
}

func (s *Service) loadTargetExportAsset(ctx context.Context, tenantID, projectID, explicitAssetID string) (*artifact.Asset, []byte, error) {
	if s.artifacts == nil {
		return nil, nil, httpx.Fail(nil, "EXPORT_UNAVAILABLE", "资产服务尚未就绪")
	}
	var chosen *artifact.Asset
	if trimmed := strings.TrimSpace(explicitAssetID); trimmed != "" {
		if uuid.Validate(trimmed) != nil {
			return nil, nil, httpx.BadRequest("导出文件标识非法")
		}
		rc, asset, err := s.artifacts.GetByID(ctx, tenantID, trimmed)
		if err != nil {
			if errors.Is(err, artifact.ErrAssetNotFound) {
				return nil, nil, httpx.NotFound("指定的导出 Word 文件不存在")
			}
			return nil, nil, err
		}
		defer rc.Close()
		if asset.Scope.ProjectID != projectID || asset.Kind != artifact.KindExport {
			return nil, nil, httpx.BadRequest("指定文件不属于当前项目的 Word 导出成品")
		}
		if int64(asset.SizeBytes) > s.maxAttachSize {
			return asset, nil, nil
		}
		data, err := io.ReadAll(io.LimitReader(rc, s.maxAttachSize+1))
		if err != nil {
			return nil, nil, err
		}
		return asset, data, nil
	}

	items, err := s.artifacts.ListByProject(ctx, tenantID, projectID, artifact.KindExport, 20, 0)
	if err != nil {
		return nil, nil, err
	}
	for _, it := range items {
		if strings.HasSuffix(strings.ToLower(it.Name), ".docx") && (it.Source == "export" || chosen == nil) {
			chosen = it
			if it.Source == "export" {
				break
			}
		}
	}
	if chosen == nil {
		return nil, nil, httpx.Fail(nil, "NO_EXPORTED_DOCX", "当前项目尚未导出过完整 Word 文档，请先点击「导出 Word」生成成品后再发送邮箱")
	}

	rc, asset, err := s.artifacts.GetByID(ctx, tenantID, chosen.ID)
	if err != nil {
		return nil, nil, err
	}
	defer rc.Close()
	if asset.SizeBytes > s.maxAttachSize {
		return asset, nil, nil
	}
	data, err := io.ReadAll(io.LimitReader(rc, s.maxAttachSize+1))
	if err != nil {
		return nil, nil, err
	}
	return asset, data, nil
}

func (s *Service) lookupProjectName(ctx context.Context, tenantID, projectID uuid.UUID) string {
	var name string
	if err := s.pool.QueryRow(ctx, `SELECT COALESCE(name, '') FROM projects WHERE id = $1 AND tenant_id = $2`, projectID, tenantID).Scan(&name); err != nil {
		return ""
	}
	return strings.TrimSpace(name)
}

func (s *Service) decryptSMTPConfig(enc []byte) (SMTPConfig, bool) {
	if len(enc) == 0 {
		return SMTPConfig{}, false
	}
	plain, err := s.cipher.Decrypt(enc)
	if err != nil {
		if s.log != nil {
			s.log.Warn("SMTP 配置解密失败", slog.String("error", err.Error()))
		}
		return SMTPConfig{}, false
	}
	var cfg SMTPConfig
	if err := json.Unmarshal([]byte(plain), &cfg); err != nil {
		return SMTPConfig{}, false
	}
	return cfg, strings.TrimSpace(cfg.Host) != ""
}

func (s *Service) smtpViewFromEncrypted(enc []byte, updatedAt time.Time) SMTPConfigView {
	cfg, ok := s.decryptSMTPConfig(enc)
	if !ok {
		return SMTPConfigView{Port: 465, UseTLS: true}
	}
	hasPwd := strings.TrimSpace(cfg.Password) != ""
	var masked string
	if hasPwd {
		masked = secret.MaskKey(cfg.Password)
	}
	return SMTPConfigView{
		Configured:     strings.TrimSpace(cfg.Host) != "" && strings.TrimSpace(cfg.FromEmail) != "",
		Host:           cfg.Host,
		Port:           cfg.Port,
		Username:       cfg.Username,
		HasPassword:    hasPwd,
		MaskedPassword: masked,
		FromEmail:      cfg.FromEmail,
		FromName:       cfg.FromName,
		UseTLS:         cfg.UseTLS,
		UpdatedAt:      updatedAt.UTC().Format(time.RFC3339),
	}
}

func toEmailDeliveryLogView(row store.EmailDeliveryLog) EmailDeliveryLogView {
	var aid, sentAt string
	if row.AssetID != nil {
		aid = row.AssetID.String()
	}
	if row.SentAt != nil {
		sentAt = row.SentAt.UTC().Format(time.RFC3339)
	}
	return EmailDeliveryLogView{
		ID:             row.ID.String(),
		ProjectID:      row.ProjectID.String(),
		AssetID:        aid,
		RecipientEmail: row.RecipientEmail,
		Status:         row.Status,
		ErrorMessage:   row.ErrorMessage,
		CreatedAt:      row.CreatedAt.UTC().Format(time.RFC3339),
		SentAt:         sentAt,
	}
}

func truncateErrMsg(msg string) string {
	const maxLen = 500
	if len(msg) <= maxLen {
		return msg
	}
	return msg[:maxLen] + "…"
}

// Keep unused error reference check satisfied if needed across builds.
var _ = pgx.ErrNoRows
