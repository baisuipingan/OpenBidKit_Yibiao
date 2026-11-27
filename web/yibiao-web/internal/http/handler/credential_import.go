package handler

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"slices"
	"strings"
	"unicode"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/labstack/echo/v4"

	"github.com/patrick/yibiao-web/internal/http/httpx"
	"github.com/patrick/yibiao-web/internal/service/upload"
)

const credentialFixtureName = "credential-library.json"

var credentialFixtureFields = map[string]string{
	"profile":     "companyName unifiedSocialCreditCode phone email legalRepresentative registeredCapital operatingPeriodStart operatingPeriodEnd address businessScope industry companyType insuredEmployeeCount postalCode fax legalRepresentativeIdNumber lastYearEmployeeCount lastYearRevenue lastYearTotalAssets companyIntro taxCertificateDate taxCertificateNote auditReportDate auditReportNote socialSecurityCertificateDate socialSecurityCertificateNote bankAccountName bankAccountNumber bankName bankRoutingNumber watermarkEnabled watermarkContent",
	"certificate": "name number validityMode validFrom validTo",
	"employee":    "name idNumber position professionalTitle gender phone idValidityMode idValidFrom idValidTo education school major introduction",
	"project":     "projectName projectNumber customerName projectType projectManager contractAmount startDate endDate projectStatus introduction",
	"other":       "name note",
}

var credentialFixtureCollections = []string{"certificates", "employees", "projects", "otherMaterials"}

type credentialImportRequest struct {
	Manifest string            `json:"manifest"`
	Files    map[string]string `json:"files"`
}

type credentialFixtureEntity struct {
	Data   json.RawMessage
	Images []credentialUpload
}

type credentialFixture struct {
	Profile credentialFixtureEntity
	Records map[string][]credentialFixtureEntity
}

func (c *Credential) ImportTestData(e echo.Context) error {
	tenant, _ := identity(e)
	enabled, err := c.settings.DeveloperMode(e.Request().Context(), tenant)
	if err != nil {
		return httpx.Internal(err)
	}
	if !enabled {
		return httpx.Forbidden("请先启用开发者模式")
	}
	var req credentialImportRequest
	if err := e.Bind(&req); err != nil || req.Manifest == "" {
		return httpx.BadRequest("请选择包含 " + credentialFixtureName + " 的测试数据文件夹")
	}
	fixture, err := c.prepareCredentialFixture(requestUploadOwner(e), req)
	if err != nil {
		return httpx.BadRequest(err.Error())
	}
	snapshot, err := c.mutate(e, func(write credentialWrite) error {
		return write.replaceCredentialFixture(fixture)
	})
	if err != nil {
		return httpx.Internal(err)
	}
	counts := map[string]int{
		"certificates": len(snapshot.Certificates), "employees": len(snapshot.Employees),
		"projects": len(snapshot.Projects), "otherMaterials": len(snapshot.OtherMaterials), "images": len(snapshot.Images),
	}
	return httpx.OK(e, map[string]any{"snapshot": snapshot, "counts": counts, "fileDeleteFailures": []string{}})
}

func (c *Credential) prepareCredentialFixture(owner upload.Owner, req credentialImportRequest) (*credentialFixture, error) {
	manifestPath, err := c.uploads.Resolve(owner, req.Manifest)
	if err != nil || path.Base(manifestPath) != credentialFixtureName {
		return nil, fmt.Errorf("无法读取 %s", credentialFixtureName)
	}
	file, err := os.Open(manifestPath)
	if err != nil {
		return nil, fmt.Errorf("无法读取 %s", credentialFixtureName)
	}
	defer file.Close()
	const maxManifestBytes = 16 << 20
	raw, err := io.ReadAll(io.LimitReader(file, maxManifestBytes+1))
	if err != nil || len(raw) > maxManifestBytes {
		return nil, fmt.Errorf("无法读取 %s 或文件超过 16 MB", credentialFixtureName)
	}
	files := make(map[string]string, len(req.Files))
	for name, source := range req.Files {
		normalized, err := credentialFixturePath(name)
		if err != nil || files[normalized] != "" || source == "" {
			return nil, fmt.Errorf("上传图片的相对路径无效或重复：%s", name)
		}
		files[normalized] = source
	}
	resolved := make(map[string]credentialUpload)
	return parseCredentialFixture(raw, func(name string) (credentialUpload, error) {
		if source, ok := resolved[name]; ok {
			return source, nil
		}
		if files[name] == "" {
			return credentialUpload{}, fmt.Errorf("对应图片不存在：%s", name)
		}
		source, err := c.resolveImageUpload(owner, files[name])
		if err != nil {
			return credentialUpload{}, fmt.Errorf("无法读取对应图片 %s：%w", name, err)
		}
		source.name = path.Base(name)
		resolved[name] = source
		return source, nil
	})
}

func parseCredentialFixture(raw []byte, resolveImage func(string) (credentialUpload, error)) (*credentialFixture, error) {
	decoder := json.NewDecoder(bytes.NewReader(bytes.TrimPrefix(raw, []byte("\ufeff"))))
	decoder.UseNumber()
	var manifest map[string]any
	if err := decoder.Decode(&manifest); err != nil {
		return nil, fmt.Errorf("读取 %s 失败：%w", credentialFixtureName, err)
	}
	if manifest == nil {
		return nil, fmt.Errorf("读取 %s 失败：根节点必须是对象", credentialFixtureName)
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("读取 %s 失败：根对象后存在其他内容", credentialFixtureName)
	}
	for field := range manifest {
		if field != "profile" && !slices.Contains(credentialFixtureCollections, field) {
			return nil, fmt.Errorf("读取 %s 失败：存在未知根字段：%s", credentialFixtureName, field)
		}
	}
	fixture := &credentialFixture{Records: make(map[string][]credentialFixtureEntity)}
	profileFields := map[string]any{}
	if manifest["profile"] != nil {
		var ok bool
		profileFields, ok = manifest["profile"].(map[string]any)
		if !ok {
			return nil, errors.New("profile 必须是对象")
		}
	}
	profile, err := parseCredentialFixtureEntity(profileFields, "profile", "profile", resolveImage)
	if err != nil {
		return nil, err
	}
	fixture.Profile = profile
	for index, label := range credentialFixtureCollections {
		collection, present := manifest[label]
		if !present {
			continue
		}
		kind := credentialRecordKinds[index]
		entries, ok := collection.([]any)
		if !ok {
			return nil, fmt.Errorf("%s 必须是数组", label)
		}
		for index, entry := range entries {
			fields, _ := entry.(map[string]any)
			record, err := parseCredentialFixtureEntity(fields, kind.owner, fmt.Sprintf("%s[%d]", label, index), resolveImage)
			if err != nil {
				return nil, err
			}
			fixture.Records[kind.kind] = append(fixture.Records[kind.kind], record)
		}
	}
	return fixture, nil
}

func parseCredentialFixtureEntity(entry map[string]any, ownerType, label string, resolveImage func(string) (credentialUpload, error)) (credentialFixtureEntity, error) {
	var entity credentialFixtureEntity
	if entry == nil {
		return entity, fmt.Errorf("%s 必须是对象", label)
	}
	fields := strings.Fields(credentialFixtureFields[ownerType])
	values := make(map[string]any, len(entry))
	for field, value := range entry {
		switch {
		case field == "images":
			var err error
			entity.Images, err = parseCredentialFixtureImages(value, ownerType, label, resolveImage)
			if err != nil {
				return entity, err
			}
		case !slices.Contains(fields, field):
			return entity, fmt.Errorf("%s 包含未知字段：%s", label, field)
		case field == "watermarkEnabled":
			if _, ok := value.(bool); !ok {
				return entity, fmt.Errorf("%s.%s 必须是 true 或 false", label, field)
			}
			values[field] = value
		default:
			values[field] = credentialFixtureText(value)
		}
	}
	switch ownerType {
	case "certificate":
		if err := normalizeCredentialValidity(values, label, "validityMode", "validFrom", "validTo"); err != nil {
			return entity, err
		}
	case "employee":
		if err := normalizeCredentialValidity(values, label, "idValidityMode", "idValidFrom", "idValidTo"); err != nil {
			return entity, err
		}
	case "project":
		mode := credentialFixtureText(values["projectType"])
		if mode != "" && mode != "service" && mode != "goods" && mode != "construction" {
			return entity, fmt.Errorf("%s.projectType 无效", label)
		}
	}
	data, err := json.Marshal(values)
	entity.Data = data
	return entity, err
}

func credentialFixtureText(value any) string {
	switch value := value.(type) {
	case nil:
		return ""
	case string:
		return value
	case map[string]any:
		return "[object Object]"
	case []any:
		parts := make([]string, len(value))
		for index, item := range value {
			parts[index] = credentialFixtureText(item)
		}
		return strings.Join(parts, ",")
	default:
		return fmt.Sprint(value)
	}
}

func normalizeCredentialValidity(values map[string]any, label, field, start, end string) error {
	switch credentialFixtureText(values[field]) {
	case "range":
	case "", "long-term":
		values[start], values[end] = "", ""
	default:
		return fmt.Errorf("%s.%s 无效", label, field)
	}
	return nil
}

func parseCredentialFixtureImages(raw any, ownerType, label string, resolveImage func(string) (credentialUpload, error)) ([]credentialUpload, error) {
	groups, ok := raw.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("%s.images 必须是对象", label)
	}
	fields := strings.Fields(credentialFields[ownerType])
	for field := range groups {
		if !slices.Contains(fields, field) {
			return nil, fmt.Errorf("%s.images 包含未知图片栏目：%s", label, field)
		}
	}
	var images []credentialUpload
	for _, field := range fields {
		group, present := groups[field]
		if !present {
			continue
		}
		entries, ok := group.([]any)
		if !ok {
			return nil, fmt.Errorf("%s.images.%s 必须是数组", label, field)
		}
		for index, entry := range entries {
			itemLabel := fmt.Sprintf("%s.images.%s[%d]", label, field, index)
			name, customName, err := credentialFixtureImageEntry(entry)
			if err != nil {
				return nil, fmt.Errorf("%s %w", itemLabel, err)
			}
			source, err := resolveImage(name)
			if err != nil {
				return nil, fmt.Errorf("%s %w", itemLabel, err)
			}
			source.FieldKey, source.CustomName = field, customName
			images = append(images, source)
		}
	}
	return images, nil
}

func credentialFixtureImageEntry(entry any) (string, string, error) {
	var name, customName string
	switch item := entry.(type) {
	case string:
		name = item
	case map[string]any:
		for field := range item {
			if field != "path" && field != "customName" {
				return "", "", fmt.Errorf("包含未知字段：%s", field)
			}
		}
		name, customName = credentialFixtureText(item["path"]), credentialFixtureText(item["customName"])
	default:
		return "", "", errors.New("必须是相对路径或图片对象")
	}
	name, err := credentialFixturePath(name)
	if err != nil {
		return "", "", err
	}
	switch strings.ToLower(path.Ext(name)) {
	case ".png", ".jpg", ".jpeg", ".webp", ".bmp", ".gif":
		return name, customName, nil
	default:
		return "", "", errors.New("不是支持的图片格式")
	}
}

func credentialFixturePath(value string) (string, error) {
	name := strings.ReplaceAll(strings.TrimSpace(value), `\`, "/")
	first, _, _ := strings.Cut(name, "/")
	cleaned := path.Clean(name)
	cleanedFirst, _, _ := strings.Cut(cleaned, "/")
	if path.IsAbs(name) || strings.Contains(first, ":") || strings.Contains(cleanedFirst, ":") || strings.IndexFunc(name, unicode.IsControl) >= 0 ||
		cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", errors.New("必须是测试数据文件夹内的相对路径")
	}
	return cleaned, nil
}

func (w credentialWrite) replaceCredentialFixture(fixture *credentialFixture) error {
	rows, err := w.tx.Query(w.ctx, `
DELETE FROM credential_items WHERE tenant_id = $1
RETURNING CASE WHEN kind = 'image' THEN coalesce(data->>'assetId', data #>> '{record,assetId}') END`, w.tenantID)
	if err != nil {
		return err
	}
	oldImages, err := pgx.CollectRows(rows, pgx.RowTo[*string])
	if err != nil {
		return err
	}
	if _, err := w.tx.Exec(w.ctx, `
UPDATE credential_profiles SET data = $2, created_at = now(), updated_at = now() WHERE tenant_id = $1`, w.tenantID, fixture.Profile.Data); err != nil {
		return err
	}
	if err := w.saveImages("profile", "1", fixture.Profile.Images); err != nil {
		return err
	}
	for _, kind := range credentialRecordKinds {
		for _, record := range fixture.Records[kind.kind] {
			item, err := w.createItem(kind.kind, record.Data)
			if err != nil {
				return err
			}
			if err := w.saveImages(kind.owner, item.ID.String(), record.Images); err != nil {
				return err
			}
		}
	}
	// Keep the old objects available for deduplication until the new index is written.
	for _, assetID := range oldImages {
		if assetID != nil && uuid.Validate(*assetID) == nil {
			if err := w.assets.Delete(w.ctx, w.owner.TenantID, *assetID); err != nil {
				return err
			}
		}
	}
	return nil
}
