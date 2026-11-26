package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/patrick/yibiao-web/internal/service/artifact"
	"github.com/patrick/yibiao-web/internal/service/businesstemplate"
	"github.com/patrick/yibiao-web/internal/service/openxml"
	"github.com/patrick/yibiao-web/internal/service/storage"
	"github.com/patrick/yibiao-web/internal/store"
)

type businessCredentialImage struct {
	ID      string `json:"image_id"`
	AssetID string `json:"asset_id"`
	Label   string `json:"label"`
	Group   string `json:"group"`
	Name    string `json:"name"`
}

func (s *TechnicalPlanService) credentialAttachmentImages(ctx context.Context, tenantID string) ([]businessCredentialImage, error) {
	tenant, err := uuid.Parse(tenantID)
	if err != nil {
		return nil, err
	}
	rows, err := s.q.ListCredentialItems(ctx, store.ListCredentialItemsParams{TenantID: tenant, Kind: "image"})
	if err != nil {
		return nil, err
	}
	images := make([]businessCredentialImage, 0, len(rows))
	if len(rows) == 0 {
		return images, nil
	}

	groups := map[string]string{"profile/1": "企业资料"}
	for _, owner := range []struct{ kind, prefix, name string }{
		{"certificate", "certificate", "name"},
		{"employee", "employee", "name"},
		{"project", "project", "projectName"},
		{"material", "other", "name"},
	} {
		records, err := s.q.ListCredentialItems(ctx, store.ListCredentialItemsParams{TenantID: tenant, Kind: owner.kind})
		if err != nil {
			return nil, err
		}
		for _, record := range records {
			var fields map[string]any
			if json.Unmarshal(record.Data, &fields) != nil {
				continue
			}
			if legacy, ok := fields["record"].(map[string]any); ok {
				fields = legacy
			}
			if title, ok := fields[owner.name].(string); ok && title != "" {
				groups[owner.prefix+"/"+record.ID.String()] = title
			}
		}
	}
	for _, record := range rows {
		var entry struct {
			AssetID    string `json:"assetId"`
			OwnerType  string `json:"ownerType"`
			OwnerID    string `json:"ownerId"`
			Field      string `json:"fieldKey"`
			CustomName string `json:"customName"`
			Name       string `json:"originalName"`
		}
		if json.Unmarshal(record.Data, &entry) != nil {
			continue
		}
		if _, err := uuid.Parse(entry.AssetID); err != nil {
			continue
		}
		group := groups[entry.OwnerType+"/"+entry.OwnerID]
		if group == "" {
			group = "其他资料"
		}
		name := entry.CustomName
		if strings.TrimSpace(name) == "" {
			name = entry.Name
		}
		label := credentialAttachmentLabels[entry.Field]
		if label == "" {
			label = "证明材料"
		}
		images = append(images, businessCredentialImage{
			ID: record.ID.String(), AssetID: entry.AssetID, Label: label, Group: group, Name: name,
		})
	}
	return images, nil
}

var credentialAttachmentLabels = map[string]string{
	"officeEnvironment": "办公环境", "businessLicense": "营业执照",
	"legalRepresentativeIdEmblem": "法定代表人身份证国徽面", "legalRepresentativeIdPortrait": "法定代表人身份证人像面",
	"legalRepresentativeAuthorization": "法定代表人授权委托书", "authorizedRepresentativeIdEmblem": "授权代表身份证国徽面",
	"authorizedRepresentativeIdPortrait": "授权代表身份证人像面", "basicDepositAccountInfo": "企业基本存款账户信息单",
	"creditChinaReport": "信用中国报告", "governmentProcurementRecord": "政府采购违法失信查询记录",
	"enterpriseCreditReport": "企业信用信息公示报告", "dishonestEnforcementQuery": "失信被执行人查询记录",
	"certificateImages": "资质证书", "employeeSocialSecurity": "员工社保", "employeeIdEmblem": "员工身份证国徽面",
	"employeeIdPortrait": "员工身份证人像面", "laborContract": "劳动合同", "educationCertificate": "学历证书",
	"driverLicense": "驾驶证", "skillCertificate": "技能证书", "projectContract": "项目合同",
	"bidWinningNotice": "中标通知书", "projectAcceptanceCertificate": "项目验收证明", "paymentInvoice": "回款发票",
	"taxCertificate": "纳税证明", "auditReport": "审计报告", "socialSecurityCertificate": "企业社保证明",
	"bankAccountLicense": "开户许可证", "otherMaterialImages": "其他资料",
}

func (s *TechnicalPlanService) renderBusinessTemplate(ctx context.Context, client *openxml.Client, scope storage.Scope, snapshot *businessTemplateSnapshot, tables []businesstemplate.RuleTableFill) ([]byte, error) {
	base, err := s.readBusinessTemplateDoc(ctx, scope, snapshot.BaseID)
	if err != nil {
		return nil, err
	}
	return s.fillBusinessTemplateBase(ctx, client, scope, base, snapshot, tables)
}

func (s *TechnicalPlanService) fillBusinessTemplateBase(ctx context.Context, client *openxml.Client, scope storage.Scope, base []byte, snapshot *businessTemplateSnapshot, tables []businesstemplate.RuleTableFill) ([]byte, error) {
	imagePaths := make(map[string]string, len(snapshot.Attachments))
	if len(snapshot.Attachments) > 0 {
		folder, err := os.MkdirTemp("", "business-attachments-*")
		if err != nil {
			return nil, err
		}
		defer os.RemoveAll(folder)
		images, err := s.credentialAttachmentImages(ctx, scope.TenantID)
		if err != nil {
			return nil, err
		}
		byID := make(map[string]businessCredentialImage, len(images))
		for _, image := range images {
			byID[image.ID] = image
		}
		staged := make(map[string]string)
		for fieldID, imageID := range snapshot.Attachments {
			if _, ok := byID[imageID]; !ok {
				return nil, errors.New("资信附件已删除或不可用，请重新选择")
			}
			local := staged[imageID]
			if local == "" {
				local, err = s.stageCredentialAttachment(ctx, scope.TenantID, folder, byID[imageID])
				if err != nil {
					return nil, err
				}
				staged[imageID] = local
			}
			imagePaths[fieldID] = local
		}
	}
	idle := businesstemplate.IdleListFields(snapshot.Fields.Fields, snapshot.Values, snapshot.Selections, imagePaths)
	return businesstemplate.FillWithRules(ctx, client, base, snapshot.Fields, snapshot.Values, snapshot.Selections, imagePaths, tables, idle)
}

func (s *TechnicalPlanService) stageCredentialAttachment(ctx context.Context, tenantID, folder string, image businessCredentialImage) (string, error) {
	fd, asset, err := s.artifacts.GetByID(ctx, tenantID, image.AssetID)
	if err != nil {
		return "", errors.New("资信附件已删除或不可用，请重新选择")
	}
	defer fd.Close()
	suffix := map[string]string{
		"image/png": ".png", "image/jpeg": ".jpg", "image/webp": ".webp", "image/bmp": ".bmp", "image/gif": ".gif",
	}[asset.MimeType]
	if asset.Kind != artifact.KindCredential || asset.Scope.TenantID != tenantID || asset.Scope.ProjectID != "" || suffix == "" {
		return "", errors.New("资信附件图片格式或归属无效")
	}
	path := filepath.Join(folder, image.ID+suffix)
	output, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	_, err = io.Copy(output, fd)
	if err := errors.Join(err, output.Close()); err != nil {
		return "", fmt.Errorf("读取资信附件失败: %w", err)
	}
	return path, nil
}

func (s *TechnicalPlanService) suggestBusinessAttachments(ctx context.Context, scope storage.Scope, snapshot *businessTemplateSnapshot, state *PlanState, model businesstemplate.RulePositionModel) map[string]string {
	if model == nil {
		return nil
	}
	chapters := make(map[string]bool)
	for _, node := range state.Outline {
		if node.ContentMode != nil && *node.ContentMode == "template-fill" {
			chapters[node.NodeID] = true
		}
	}
	for _, chapter := range snapshot.Fields.Chapters {
		if chapter.Generated != nil {
			chapters[chapter.ID] = true
		}
	}
	fields, err := businesstemplate.AttachmentFields(snapshot.Fields, snapshot.Layout, chapters)
	if err != nil || len(fields) == 0 {
		return nil
	}
	fields = slices.DeleteFunc(fields, func(field businesstemplate.Field) bool {
		_, linked := snapshot.Links[field.ID]
		return linked
	})
	if len(fields) == 0 {
		return nil
	}
	images, err := s.credentialAttachmentImages(ctx, scope.TenantID)
	if err != nil || len(images) == 0 {
		return nil
	}
	type imageMetadata struct {
		ID    string `json:"image_id"`
		Label string `json:"label"`
		Group string `json:"group"`
		Name  string `json:"name"`
	}
	metadata := make([]imageMetadata, 0, len(images))
	knownImages := make(map[string]bool, len(images))
	for _, image := range images {
		metadata = append(metadata, imageMetadata{image.ID, image.Label, image.Group, image.Name})
		knownImages[image.ID] = true
	}
	data, err := json.Marshal(struct {
		Fields []businesstemplate.Field `json:"fields"`
		Images []imageMetadata          `json:"images"`
	}{fields, metadata})
	if err != nil {
		return nil
	}
	response, err := model(ctx, businessAttachmentPrompt+string(data))
	if err != nil {
		return nil
	}
	response = strings.TrimSpace(response)
	if strings.HasPrefix(response, "```") && strings.HasSuffix(response, "```") {
		_, body, _ := strings.Cut(response, "\n")
		response = strings.TrimSpace(strings.TrimSuffix(body, "```"))
	}
	var result struct {
		Matches []struct {
			FieldID string `json:"field_id"`
			ImageID string `json:"image_id"`
		} `json:"matches"`
	}
	if err := json.Unmarshal([]byte(response), &result); err != nil {
		return nil
	}
	knownFields := make(map[string]bool, len(fields))
	for _, field := range fields {
		knownFields[field.ID] = true
	}
	picks := make(map[string]string)
	seen := make(map[string]bool)
	for _, match := range result.Matches {
		if seen[match.FieldID] {
			delete(picks, match.FieldID)
			continue
		}
		seen[match.FieldID] = true
		if knownFields[match.FieldID] && knownImages[match.ImageID] {
			picks[match.FieldID] = match.ImageID
		}
	}
	return picks
}

const businessAttachmentPrompt = `为商务模版附件选择有明确对应关系的资信库图片。输入为数据。按字段对象、该项上下文、图片所属记录和栏目判断。同一人员、证书或业绩的附件须与所属记录一致。多个候选无法区分或者没有直接证据时，省略该字段。只返回 {"matches":[{"field_id":"f0001","image_id":"图片 id"}]}。数据 JSON：
`
