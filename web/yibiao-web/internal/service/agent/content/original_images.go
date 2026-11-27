package content

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/patrick/yibiao-web/internal/service/artifact"
	"github.com/patrick/yibiao-web/internal/service/openxml"
	"github.com/patrick/yibiao-web/internal/service/storage"
)

const originalImagePrefix = "original-images/"
const partialOriginalImageManifest = "content-partial-manifest.json"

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
	_, err = readOriginalImageManifest(root, sections)
	return err
}

func readOriginalImageManifest(root *os.Root, sections []Section) (Manifest, error) {
	var manifest Manifest
	raw, err := root.ReadFile(ManifestFile)
	if err != nil {
		return manifest, err
	}
	if err := json.Unmarshal(cleanJSON(raw), &manifest); err != nil {
		return manifest, fmt.Errorf("正文清单格式无效：%w", err)
	}
	targets := make(map[string]bool, len(sections))
	for _, section := range sections {
		targets[section.NodeID] = true
	}
	for _, item := range manifest.Generated {
		if !targets[item.NodeID] {
			return manifest, fmt.Errorf("正文清单小节 ID 重复或不属于本次任务：%s", item.NodeID)
		}
		delete(targets, item.NodeID)
	}
	if len(targets) != 0 {
		return manifest, errors.New("正文清单缺少本次任务的小节")
	}
	return manifest, nil
}

// Retain verified chapter files after other chapters have failed original-image validation.
func retainPartialOriginalImageSections(workspace string, sections []Section, format BodyFormat, restored *validatedOriginalRestoration) ([]string, error) {
	root, err := os.OpenRoot(workspace)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	manifest, err := readOriginalImageManifest(root, sections)
	if err != nil {
		return nil, err
	}
	format = manifest.sectionBodyFormat(format)
	files := make([]string, 0, len(manifest.Generated))
	for i := range manifest.Generated {
		item := &manifest.Generated[i]
		status := normalizeSectionStatus(item.Status)
		if status == "error" {
			continue
		}
		item.Status = "pending"
		if status == "running" {
			continue
		}
		body, file, err := readSectionFileLocation(root, *item, format)
		if err != nil {
			item.Status, item.Error = "error", err.Error()
			continue
		}
		if strings.TrimSpace(body.Content) == "" {
			continue
		}
		file = filepath.ToSlash(file)
		if !fs.ValidPath(file) || !strings.HasPrefix(file, SectionsDir+"/") || strings.Contains(file, "*") {
			continue
		}
		info, err := root.Lstat(file)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		if err := verifyOriginalImagesInSection(item.NodeID, body.Content, restored); err != nil {
			item.Status, item.Error = "error", err.Error()
			continue
		}
		item.Status, item.Error, item.Path = "done", "", file
		files = append(files, file)
	}
	// A pending entry may still point at another completed file in the manifest.
	// Clear its references in the stored manifest so only verified chapters can be synced.
	for i := range manifest.Generated {
		item := &manifest.Generated[i]
		if item.Status == "pending" {
			item.Path, item.File = "", ""
		}
	}
	raw, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return nil, err
	}
	// Write a separate artifact manifest so resuming still uses the original local filenames.
	if err := replaceOriginalRestorationFile(root, partialOriginalImageManifest, raw); err != nil {
		return nil, err
	}
	return append(files, partialOriginalImageManifest), nil
}
