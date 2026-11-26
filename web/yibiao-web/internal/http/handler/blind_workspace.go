package handler

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/labstack/echo/v4"

	"github.com/patrick/yibiao-web/internal/http/httpx"
	"github.com/patrick/yibiao-web/internal/service/blind"
	"github.com/patrick/yibiao-web/internal/service/storage"
	"github.com/patrick/yibiao-web/internal/service/textutil"
	"github.com/patrick/yibiao-web/internal/store"
)

func (h *Blind) reserve(id uuid.UUID) (func(), error) {
	if _, busy := h.busy.LoadOrStore(id, true); busy {
		return nil, httpx.Conflict("TASK_RUNNING", "当前暗标检查或修复正在运行")
	}
	var once sync.Once
	return func() { once.Do(func() { h.busy.Delete(id) }) }, nil
}

func (h *Blind) input(ctx context.Context, check store.BlindCheck) (string, string, map[string]any, string, []string, error) {
	key, err := h.q.BlindInputFileKey(ctx, check.ID)
	if err != nil {
		return "", "", nil, "", nil, err
	}
	dir := filepath.Join(h.workDir, check.TenantID.String(), check.ProjectID.String())
	if key == "" {
		dir = filepath.Join(h.workDir, check.TenantID.String()[:8], check.ProjectID.String()[:8])
		key = textutil.SafeFileName(check.FileName)
	}
	profile, name, err := h.profile(ctx, check.TenantID, check.PresetID, check.CustomProfile)
	if err != nil {
		return "", "", nil, "", nil, err
	}
	var words []string
	if check.UseCredentialWords {
		credentialWords, err := h.credentialWords(ctx, check.TenantID)
		if err != nil {
			return "", "", nil, "", nil, err
		}
		for _, word := range credentialWords {
			words = append(words, word.Value)
		}
	}
	encoded, err := json.Marshal([]any{key, check.FileSize, check.PresetID, profile, check.ManualWords, check.UseCredentialWords, words})
	if err != nil {
		return "", "", nil, "", nil, err
	}
	return filepath.Join(dir, key), storage.HashBytes(encoded), profile, name, words, nil
}

type blindCredentialWord struct {
	Label string `json:"label"`
	Value string `json:"value"`
}

var blindCredentialFields = [...]struct{ key, label string }{
	{"companyName", "企业名称"},
	{"unifiedSocialCreditCode", "统一社会信用代码"},
	{"legalRepresentative", "法定代表人"},
	{"phone", "联系电话"},
	{"email", "电子邮箱"},
	{"address", "注册地址"},
	{"bankAccountName", "开户名称"},
	{"bankAccountNumber", "银行账号"},
}

func (h *Blind) credentialWords(ctx context.Context, tenantID uuid.UUID) ([]blindCredentialWord, error) {
	profile, err := h.q.GetCredentialProfile(ctx, tenantID)
	out := make([]blindCredentialWord, 0, len(blindCredentialFields)+1)
	if errors.Is(err, pgx.ErrNoRows) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	var data map[string]any
	if err := json.Unmarshal(profile.Data, &data); err != nil {
		return nil, err
	}
	for _, field := range blindCredentialFields {
		raw, _ := data[field.key].(string)
		value := strings.TrimSpace(raw)
		if utf8.RuneCountInString(value) < 2 {
			continue
		}
		out = append(out, blindCredentialWord{Label: field.label, Value: value})
		if field.key == "companyName" {
			for _, suffix := range []string{"集团股份有限公司", "集团有限公司", "股份有限公司", "有限责任公司", "有限公司"} {
				short, matched := strings.CutSuffix(value, suffix)
				if !matched {
					continue
				}
				short = strings.TrimSpace(short)
				if utf8.RuneCountInString(short) >= 4 {
					out = append(out, blindCredentialWord{Label: "企业简称", Value: short})
				}
				break
			}
		}
	}
	return out, nil
}

func (h *Blind) profile(ctx context.Context, tenantID uuid.UUID, presetID string, raw []byte) (map[string]any, string, error) {
	var custom map[string]any
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &custom)
	}
	if id, err := uuid.Parse(presetID); err == nil {
		preset, err := h.q.GetBlindCustomPreset(ctx, tenantID, id)
		if err != nil {
			return nil, "", err
		}
		if err := json.Unmarshal(preset.Profile, &custom); err != nil {
			return nil, "", err
		}
		profile, _, err := blind.ResolveProfile("builtin-general", custom)
		return profile, preset.Name, err
	}
	return blind.ResolveProfile(presetID, custom)
}

func (h *Blind) CreatePreset(c echo.Context) error {
	tid, err := tenantUUID(c)
	if err != nil {
		return err
	}
	pid, err := projectUUID(c)
	if err != nil {
		return err
	}
	var req struct {
		Name       string `json:"name"`
		BasePreset string `json:"basePresetId"`
	}
	if err := c.Bind(&req); err != nil {
		return httpx.BadRequest("请求体格式错误")
	}
	ctx := c.Request().Context()
	profile, name, err := h.profile(ctx, tid, req.BasePreset, nil)
	if errors.Is(err, pgx.ErrNoRows) {
		return httpx.NotFound("预设不存在")
	}
	if err != nil {
		return httpx.Internal(err)
	}
	raw, err := json.Marshal(profile)
	if err != nil {
		return httpx.Internal(err)
	}
	preset := store.BlindCustomPreset{ID: uuid.New(), Name: firstNonEmptyStr(strings.TrimSpace(req.Name), name+" 副本"), Profile: raw}
	check, err := h.q.GetBlindCheck(ctx, store.GetBlindCheckParams{TenantID: tid, ProjectID: pid})
	if err != nil {
		return httpx.BadRequest("请先导入文件")
	}
	if err := h.q.CreateBlindCustomPreset(ctx, tid, preset); err != nil {
		return httpx.Internal(err)
	}
	err = h.q.UpdateBlindCheckPreset(ctx, store.UpdateBlindCheckPresetParams{
		TenantID: tid, ProjectID: pid, PresetID: preset.ID.String(),
		ManualWords: check.ManualWords, UseCredentialWords: check.UseCredentialWords,
	})
	if err != nil {
		return httpx.Internal(err)
	}
	return httpx.OK(c, preset)
}

func (h *Blind) UpdatePreset(c echo.Context) error {
	tid, err := tenantUUID(c)
	if err != nil {
		return err
	}
	var req struct {
		PresetID uuid.UUID `json:"presetId"`
		Patch    struct {
			Name    *string        `json:"name"`
			Profile map[string]any `json:"profile"`
		} `json:"patch"`
	}
	if err := c.Bind(&req); err != nil || req.PresetID == uuid.Nil {
		return httpx.BadRequest("请选择自定义预设")
	}
	ctx := c.Request().Context()
	preset, err := h.q.GetBlindCustomPreset(ctx, tid, req.PresetID)
	if errors.Is(err, pgx.ErrNoRows) {
		return httpx.NotFound("预设不存在")
	}
	if err != nil {
		return httpx.Internal(err)
	}
	if req.Patch.Name != nil {
		preset.Name = strings.TrimSpace(*req.Patch.Name)
		if preset.Name == "" {
			return httpx.BadRequest("预设名称不能为空")
		}
	}
	if req.Patch.Profile != nil {
		profile, _, err := blind.ResolveProfile("builtin-general", req.Patch.Profile)
		if err != nil {
			return httpx.BadRequest("预设格式无效")
		}
		preset.Profile, err = json.Marshal(profile)
		if err != nil {
			return httpx.Internal(err)
		}
	}
	if err := h.q.UpdateBlindCustomPreset(ctx, tid, preset); err != nil {
		return httpx.Internal(err)
	}
	return httpx.OK(c, preset)
}

func (h *Blind) DeletePreset(c echo.Context) error {
	tid, err := tenantUUID(c)
	if err != nil {
		return err
	}
	var req struct {
		PresetID uuid.UUID `json:"presetId"`
	}
	if err := c.Bind(&req); err != nil || req.PresetID == uuid.Nil {
		return httpx.BadRequest("请选择自定义预设")
	}
	if err := h.q.DeleteBlindCustomPreset(c.Request().Context(), tid, req.PresetID); err != nil {
		return httpx.Internal(err)
	}
	return h.ListPresets(c)
}
