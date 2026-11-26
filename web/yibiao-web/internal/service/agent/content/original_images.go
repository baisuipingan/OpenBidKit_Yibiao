package content

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/patrick/yibiao-web/internal/service/artifact"
	"github.com/patrick/yibiao-web/internal/service/openxml"
	"github.com/patrick/yibiao-web/internal/service/storage"
)

const originalImagePrefix = "original-images/"

const originalImagePathPattern = `original-images/[0-9a-f]{64}\.[a-z0-9]{2,5}`

var originalImagePattern = regexp.MustCompile(`!\[[^\n\]]*\]\((` + originalImagePathPattern + `)\)|` +
	`<(?i:img)\b[^>\n]*?\s+(?i:src)\s*=\s*["'](` + originalImagePathPattern + `)["'][^>\n]*>`)

func originalImageReferences(markdown string) []string {
	var references []string
	for _, match := range originalImagePattern.FindAllStringSubmatch(markdown, -1) {
		if match[1] != "" {
			references = append(references, match[1])
		} else {
			references = append(references, match[2])
		}
	}
	return references
}

// VerifyOriginalImageAssets checks that embedded media still matches its stored name.
func VerifyOriginalImageAssets(ctx context.Context, assets *artifact.Service, scope storage.Scope, source []byte) error {
	seen := make(map[string]bool)
	for _, ref := range originalImageReferences(string(source)) {
		if seen[ref] {
			continue
		}
		seen[ref] = true
		reader, meta, err := assets.Get(ctx, scope, ref, 0)
		if err != nil {
			return fmt.Errorf("原方案图片缺失，请重新导入原 Word：%s", path.Base(ref))
		}
		expectedHash := strings.TrimSuffix(path.Base(ref), path.Ext(ref))
		hash := sha256.New()
		_, readErr := io.Copy(hash, reader)
		closeErr := reader.Close()
		if readErr != nil || closeErr != nil || meta.Kind != artifact.KindImage ||
			meta.ContentHash != expectedHash || hex.EncodeToString(hash.Sum(nil)) != expectedHash {
			return fmt.Errorf("原方案图片校验失败，请重新导入原 Word：%s", path.Base(ref))
		}
	}
	return nil
}

func originalImageReferencesInBody(body string) []string {
	if !strings.HasPrefix(body, openxml.RestrictedBodyPrefix) {
		return originalImageReferences(body)
	}
	return originalImageAssetReferences(openxml.RestrictedBodyAssetReferences(body))
}

func originalImageAssetReferences(references []string) []string {
	var originals []string
	for _, ref := range references {
		if strings.HasPrefix(ref, originalImagePrefix) {
			originals = append(originals, ref)
		}
	}
	return originals
}

func (r *validatedOriginalRestoration) originalImagesForNode(nodeID string) []string {
	if r != nil {
		for _, section := range r.Sections {
			if section.NodeID == nodeID {
				return section.OriginalImages
			}
		}
	}
	return nil
}

func verifyOriginalImagesInSection(nodeID, body string, restored *validatedOriginalRestoration) error {
	if restored == nil {
		return errors.New("原方案图片尚未完成还原")
	}
	if !slices.Equal(originalImageReferencesInBody(body), restored.originalImagesForNode(nodeID)) {
		return fmt.Errorf("小节 %s 的原方案图片遗漏、重复或顺序错误，请按还原材料保留全部原图引用", nodeID)
	}
	return nil
}

func protectOriginalImageProgress(items []SectionProgress, restored *validatedOriginalRestoration) (int, error) {
	var problems []error
	var done int
	for i := range items {
		item := &items[i]
		if item.Status != "success" {
			continue
		}
		if err := verifyOriginalImagesInSection(item.NodeID, item.Content, restored); err != nil {
			item.Status, item.Error = "pending", err.Error()
			item.Content, item.text, item.Words = "", "", 0
			problems = append(problems, err)
			continue
		}
		done++
	}
	return done, errors.Join(problems...)
}

func checkOriginalImageManifest(workspace string, sections []Section) error {
	root, err := os.OpenRoot(workspace)
	if err != nil {
		return err
	}
	defer root.Close()
	raw, err := root.ReadFile(ManifestFile)
	if err != nil {
		return err
	}
	var manifest Manifest
	if err := json.Unmarshal(cleanJSON(raw), &manifest); err != nil {
		return fmt.Errorf("正文清单格式无效：%w", err)
	}
	targets := make(map[string]bool, len(sections))
	for _, section := range sections {
		targets[section.NodeID] = true
	}
	for _, item := range manifest.Generated {
		if !targets[item.NodeID] {
			return fmt.Errorf("正文清单小节 ID 重复或不属于本次任务：%s", item.NodeID)
		}
		delete(targets, item.NodeID)
	}
	if len(targets) != 0 {
		return errors.New("正文清单缺少本次任务的小节")
	}
	return nil
}
