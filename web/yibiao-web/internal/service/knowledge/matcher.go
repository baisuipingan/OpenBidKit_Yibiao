package knowledge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"sort"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patrick/yibiao-web/internal/service/agent/content"
	"github.com/patrick/yibiao-web/internal/service/artifact"
	"github.com/patrick/yibiao-web/internal/store"
)

// Matcher loads the project's selected documents and matches their entries to chapters.
type Matcher struct {
	q         *store.Queries
	artifacts *artifact.Service
}

func NewMatcher(q *store.Queries, artifacts *artifact.Service) *Matcher {
	return &Matcher{q: q, artifacts: artifacts}
}

type MatchOptions struct {
	MaxPerSection int
	ManualOnly    bool
	DocumentIDs   []string
}

// PrepareReferences returns the selected source files and fills the chapter hints.
// Only selected, successfully processed documents participate in either match path.
func (m *Matcher) PrepareReferences(ctx context.Context, tenantID, projectID string, sections []content.Section, opts MatchOptions) (map[string][]byte, error) {
	if len(opts.DocumentIDs) == 0 {
		return nil, nil
	}
	tenant, err := uuid.Parse(tenantID)
	if err != nil {
		return nil, err
	}
	project, err := uuid.Parse(projectID)
	if err != nil {
		return nil, err
	}

	files := make(map[string][]byte)
	var catalog []content.KnowledgeSource
	var refs []content.KnowledgeRef
	seen := make(map[uuid.UUID]bool, len(opts.DocumentIDs))
	for _, id := range opts.DocumentIDs {
		docID, err := uuid.Parse(strings.TrimSpace(id))
		if err != nil {
			return nil, errors.New("所选知识库文档不可用，请检查后重新选择")
		}
		if seen[docID] {
			continue
		}
		seen[docID] = true
		doc, err := m.q.GetKnowledgeDocument(ctx, store.GetKnowledgeDocumentParams{DocumentID: docID, TenantID: tenant})
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && doc.ProjectID != nil && *doc.ProjectID != project) {
			return nil, errors.New("所选知识库文档不可用，请检查后重新选择")
		}
		if err != nil {
			return nil, err
		}
		if doc.Status != StatusReady || doc.MarkdownAssetID == nil {
			return nil, fmt.Errorf("所选知识库文档 %q 缺少可用正文，请检查处理状态", doc.FileName)
		}
		items, err := m.q.ListKnowledgeItems(ctx, store.ListKnowledgeItemsParams{TenantID: tenant, DocumentID: &docID, Lim: math.MaxInt32})
		if err != nil {
			return nil, err
		}
		source := content.KnowledgeSource{ID: docID.String(), Name: doc.FileName}
		if !opts.ManualOnly {
			reader, _, err := m.artifacts.GetByID(ctx, tenantID, doc.MarkdownAssetID.String())
			if err != nil {
				return nil, fmt.Errorf("无法读取所选知识库文档 %q，请检查后重新选择", doc.FileName)
			}
			data, err := io.ReadAll(reader)
			_ = reader.Close()
			if err != nil {
				return nil, fmt.Errorf("无法读取所选知识库文档 %q，请检查后重新选择", doc.FileName)
			}
			if len(bytes.TrimSpace(data)) == 0 {
				return nil, fmt.Errorf("所选知识库文档 %q 正文为空，请检查后重新选择", doc.FileName)
			}
			source.File = "knowledge/" + source.ID + ".md"
			files[source.File] = data
		}
		for _, item := range items {
			if item.ReviewStatus == "rejected" {
				continue
			}
			ref := content.KnowledgeRef{ID: source.ID + "::" + item.ItemID, Title: item.Title, Resume: item.Resume,
				Content: item.Content, Source: doc.FileName, File: source.File}
			refs = append(refs, ref)
			source.Items = append(source.Items, content.KnowledgeItemSummary{ID: ref.ID, Title: ref.Title, Summary: ref.Resume})
		}
		if source.File != "" || len(source.Items) > 0 {
			catalog = append(catalog, source)
		}
	}
	if len(catalog) == 0 {
		return nil, nil
	}

	if len(sections) > 0 {
		manual, err := m.q.ListNodesWithKnowledge(ctx, tenant)
		if err != nil {
			return nil, err
		}
		byNode := make(map[string][]string, len(manual))
		for _, node := range manual {
			var ids []string
			if err := json.Unmarshal(node.KnowledgeItemIds, &ids); err == nil {
				byNode[node.NodeID.String()] = ids
			}
		}
		fillReferenceHints(sections, refs, byNode, opts)
	}
	if opts.ManualOnly {
		return nil, nil
	}
	files[content.KnowledgeCatalogFile], err = json.MarshalIndent(catalog, "", "  ")
	return files, err
}

func fillReferenceHints(sections []content.Section, refs []content.KnowledgeRef, manual map[string][]string, opts MatchOptions) {
	byID := make(map[string]content.KnowledgeRef, len(refs))
	legacy := make(map[string]string, len(refs))
	for _, ref := range refs {
		byID[ref.ID] = ref
		_, itemID, _ := strings.Cut(ref.ID, "::")
		if _, exists := legacy[itemID]; exists {
			legacy[itemID] = "" // A legacy ID shared by multiple documents is ambiguous.
		} else {
			legacy[itemID] = ref.ID
		}
	}
	limit := opts.MaxPerSection
	if limit <= 0 {
		limit = 3
	}
	for i := range sections {
		section := &sections[i]
		seen := make(map[string]bool)
		for _, id := range manual[section.NodeID] {
			if legacy[id] != "" {
				id = legacy[id]
			}
			if ref, ok := byID[id]; ok && !seen[id] {
				section.KnowledgeRefs = append(section.KnowledgeRefs, ref)
				seen[id] = true
			}
		}
		if len(section.KnowledgeRefs) == 0 && !opts.ManualOnly {
			section.KnowledgeRefs = rankedReferences(*section, refs, limit)
		}
		for j := range section.KnowledgeRefs {
			if section.KnowledgeRefs[j].File != "" {
				section.KnowledgeRefs[j].Content = ""
			}
		}
	}
}

func rankedReferences(section content.Section, refs []content.KnowledgeRef, limit int) []content.KnowledgeRef {
	keywords := extractKeywords(section.Title + " " + truncateRunes(section.Description, 60))
	if len(keywords) == 0 {
		return nil
	}
	type match struct {
		ref   content.KnowledgeRef
		score float64
	}
	var matches []match
	for _, ref := range refs {
		var score float64
		for _, keyword := range keywords {
			score += scoreMatch(keyword, ref.Title, ref.Resume, ref.Content)
		}
		if score > 0 {
			matches = append(matches, match{ref: ref, score: score})
		}
	}
	sort.SliceStable(matches, func(i, j int) bool { return matches[i].score > matches[j].score })
	var selected []content.KnowledgeRef
	for _, candidate := range matches[:min(limit, len(matches))] {
		selected = append(selected, candidate.ref)
	}
	return selected
}

// scoreMatch 计算匹配分。
//
// 权重设计：标题命中 > 摘要命中 > 正文命中。
// 标题命中说明这条知识就是讲这个主题的，价值最高。
func scoreMatch(keyword, title, resume, content string) float64 {
	kw := strings.ToLower(keyword)

	score := 0.0
	if strings.Contains(strings.ToLower(title), kw) {
		score += 3.0
	}
	if strings.Contains(strings.ToLower(resume), kw) {
		score += 1.5
	}
	if strings.Contains(strings.ToLower(content), kw) {
		score += 1.0
	}
	return score
}

// extractKeywords 从查询里提取关键词。
//
// **核心难点：中文没有空格**。
//
// 直接用整串检索必然失败：
//
//	标题「应用架构与微服务化设计」
//	知识库内容「后端使用 Spring Cloud 微服务框架」
//	LIKE '%应用架构与微服务化设计%' → 0 条
//
// 所以要拆成短的语义单元：
//   - 拉丁词/数字：原样保留（"B/S"、"PostgreSQL"、"2.2" 本身有信息量）
//   - 中文：按分隔符切开后，再切成 2-4 字的 n-gram
//     取 3-gram 优先（2 字太泛，"架构"、"设计" 到处都有；
//     4 字以上命中率低）
//
// 这样「微服务化设计」会拆出「微服务」「服务化」「务化设」等，
// 其中「微服务」能命中知识库。
func extractKeywords(query string) []string {
	// 泛化词黑名单
	stopwords := map[string]bool{
		"项目": true, "方案": true, "要求": true, "内容": true, "说明": true,
		"介绍": true, "概述": true, "分析": true, "设计": true, "实现": true,
		"建设": true, "系统": true, "管理": true, "服务": true, "技术": true,
		"架构": true, "应用": true, "平台": true, "体系": true, "机制": true,
		"的": true, "和": true, "与": true, "及": true, "等": true,
		"2.1": true, "2.2": true, "2.3": true, "1.1": true, "1.2": true,
	}

	out := make([]string, 0, 12)
	seen := make(map[string]bool)

	add := func(kw string) {
		kw = strings.TrimSpace(kw)
		if kw == "" || stopwords[kw] || seen[kw] {
			return
		}
		n := len([]rune(kw))
		if n < 2 {
			return
		}
		seen[kw] = true
		out = append(out, kw)
	}

	// 切分符
	sep := func(r rune) bool {
		switch r {
		case ' ', '\t', '\n', '\r', '、', '，', ',', '。', '.', '；', ';',
			'：', ':', '（', '）', '(', ')', '【', '】', '[', ']', '/', '|', '>', '-':
			return true
		}
		return false
	}

	for _, piece := range strings.FieldsFunc(query, sep) {
		piece = strings.TrimSpace(piece)
		if piece == "" {
			continue
		}

		runes := []rune(piece)

		// 纯拉丁/数字：整串保留（"PostgreSQL"、"B"、"2"）
		if !containsCJKRune(runes) {
			if len(runes) <= 20 {
				add(piece)
			}
			continue
		}

		// 中文串：先整串试（短的有意义，如「微服务」）
		if len(runes) >= 2 && len(runes) <= 4 {
			add(piece)
			continue
		}

		// 长的切 2-gram。
		//
		// **为什么不用 3-gram**：
		//   "应用架构与微服务化设计" 的 3-gram 是
		//   「应用架」「用架构」「架构与」「构与微」「与微服」…
		//   全是跨词边界的碎片，一个都匹配不到真实内容。
		//
		//   2-gram 是「应用」「用架」「架构」「构与」「与微」
		//   「微服」「服务」「务化」「化设」「设计」——
		//   其中「架构」「服务」「设计」都是真实存在的词，
		//   ILIKE 能命中 "微服务"、"架构" 这类内容。
		for i := 0; i+2 <= len(runes); i++ {
			add(string(runes[i : i+2]))
		}
	}

	// 最多 8 个关键词
	if len(out) > 8 {
		out = out[:8]
	}

	return out
}

// containsCJKRune 判断是否含中日韩字符。
func containsCJKRune(runes []rune) bool {
	for _, r := range runes {
		if r >= 0x4E00 && r <= 0x9FFF {
			return true
		}
	}
	return false
}

// truncateRunes 按字符截断。
func truncateRunes(s string, n int) string {
	runes := []rune(s)
	if len(runes) <= n {
		return s
	}
	return string(runes[:n])
}
