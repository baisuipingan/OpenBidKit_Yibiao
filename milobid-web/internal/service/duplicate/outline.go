package duplicate

import (
	"context"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strings"
	"unicode"
)

type OutlineItem struct {
	ID              string   `json:"id"`
	Level           int      `json:"level"`
	Number          string   `json:"number,omitempty"`
	Title           string   `json:"title"`
	NormalizedTitle string   `json:"normalized_title"`
	PathTitles      []string `json:"path_titles"`
	NormalizedPath  string   `json:"normalized_path"`
	Source          string   `json:"source"`
	Confidence      float64  `json:"confidence"`
	Order           int      `json:"order"`
	ParentID        string   `json:"parent_id,omitempty"`
	FromTender      bool     `json:"from_tender"`
	TenderSentence  string   `json:"matched_tender_sentence,omitempty"`
	DuplicateGroups []string `json:"duplicate_group_ids"`
	SimilarGroups   []string `json:"similar_group_ids"`
}

type OutlineFile struct {
	FileID             string        `json:"file_id"`
	FileName           string        `json:"file_name"`
	Status             string        `json:"status"`
	Source             string        `json:"source,omitempty"`
	Confidence         float64       `json:"confidence"`
	ItemCount          int           `json:"item_count"`
	TenderMatchedCount int           `json:"tender_matched_count"`
	Items              []OutlineItem `json:"items"`
}

type OutlineGroup struct {
	ID      string              `json:"id"`
	Type    string              `json:"type"`
	Title   string              `json:"title"`
	Score   float64             `json:"score"`
	FileIDs []string            `json:"file_ids"`
	ItemIDs map[string][]string `json:"item_ids"`
	Paths   map[string][]string `json:"paths"`
}

type OutlinePair struct {
	FileAID         string  `json:"file_a_id"`
	FileBID         string  `json:"file_b_id"`
	Score           float64 `json:"score"`
	TitleOverlap    float64 `json:"title_overlap"`
	PathOverlap     float64 `json:"path_overlap"`
	OrderSimilarity float64 `json:"order_similarity"`
	SharedCount     int     `json:"shared_count"`
	Risk            string  `json:"risk"`
}

type extractionProgress struct {
	Status    string `json:"status"`
	Completed int    `json:"completed"`
	Total     int    `json:"total"`
}

type OutlineReport struct {
	TenderSentenceCount    int                `json:"tenderSentenceCount"`
	TenderMatchedItemCount int                `json:"tenderMatchedItemCount"`
	Extraction             extractionProgress `json:"extraction"`
	Files                  []OutlineFile      `json:"files"`
	DuplicateGroups        []OutlineGroup     `json:"duplicateGroups"`
	PairwiseSimilarities   []OutlinePair      `json:"pairwiseSimilarities"`
}

var (
	outlineHeading     = regexp.MustCompile(`^\s*(#{1,6})\s+(.+)`)
	outlinePage        = regexp.MustCompile(`(?:\.{2,}|…{2,}|·{2,}|[ \t]{3,}|[ \t]+)[ \t]*[0-9]{1,4}\s*$`)
	outlineNumber      = regexp.MustCompile(`^((?:第[一二三四五六七八九十百千万0-9]+[章节篇部](?:分)?|[0-9]+(?:\.[0-9]+)*[.)、．]?|[一二三四五六七八九十]+[、.．]|[（(][一二三四五六七八九十0-9]+[）)]|[①②③④⑤⑥⑦⑧⑨⑩⑪⑫⑬⑭⑮⑯⑰⑱⑲⑳]))[\s　]*(.+)$`)
	outlineImageSyntax = regexp.MustCompile(`!\[[^]]*\]\([^)]*\)`)
	outlineLinkSyntax  = regexp.MustCompile(`\[([^]]*)\]\([^)]*\)`)
	outlineHTML        = regexp.MustCompile(`<[^>]+>`)
	outlineTenderBreak = regexp.MustCompile(`[。！？!?；;|\n]+`)
)

type outlineCandidate struct {
	number, title, source string
	level                 int
	confidence            float64
}

func cleanOutline(text string) string {
	text = outlineImageSyntax.ReplaceAllString(text, " ")
	text = outlineLinkSyntax.ReplaceAllString(text, "$1")
	text = outlineHTML.ReplaceAllString(text, " ")
	text = strings.NewReplacer("&nbsp;", " ", "&lt;", "<", "&gt;", ">", "&amp;", "&").Replace(text)
	text = strings.TrimLeft(strings.TrimSpace(text), "#-+> ")
	text = strings.Map(func(r rune) rune {
		if strings.ContainsRune("`*_~", r) {
			return -1
		}
		return r
	}, text)
	return strings.TrimSpace(text)
}

func normalizeOutline(title string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, cleanOutline(title))
}

func catalogHeading(line string) bool {
	switch normalizeOutline(line) {
	case "目录", "目次", "contents":
		return true
	}
	return false
}

func splitOutlineNumber(text string) (number, title string, level int) {
	parts := outlineNumber.FindStringSubmatch(text)
	if len(parts) == 0 || len([]rune(normalizeOutline(parts[2]))) < 2 {
		return "", text, 1
	}
	number, title = strings.TrimRight(parts[1], "."), strings.TrimSpace(parts[2])
	switch {
	case strings.HasPrefix(number, "（"), strings.HasPrefix(number, "("), strings.ContainsAny(number, "①②③④⑤⑥⑦⑧⑨⑩⑪⑫⑬⑭⑮⑯⑰⑱⑲⑳"):
		return number, title, 2
	default:
		return number, title, strings.Count(number, ".") + 1
	}
}

func outlineCandidates(markdown string) []outlineCandidate {
	var catalog, headings, semantic []outlineCandidate
	catalogLines, misses := 0, 0
	for _, line := range strings.Split(markdown, "\n") {
		raw := cleanOutline(line)
		if catalogHeading(raw) {
			catalogLines = 1
			continue
		}
		if catalogLines > 0 && catalogLines < 180 && misses < 10 {
			catalogLines++
			entry := strings.TrimSpace(strings.ReplaceAll(strings.Trim(raw, "|"), "|", " "))
			hasPage := outlinePage.MatchString(entry)
			if hasPage {
				entry = strings.TrimSpace(outlinePage.ReplaceAllString(entry, ""))
			}
			number, title, level := splitOutlineNumber(entry)
			if (number != "" || hasPage) && len([]rune(normalizeOutline(title))) >= 2 {
				catalog = append(catalog, outlineCandidate{number, title, "catalog", level, .92})
				misses = 0
			} else if len(catalog) > 0 {
				misses++
			}
		}
		if len(headings) < 260 {
			if match := outlineHeading.FindStringSubmatch(line); len(match) > 0 {
				number, title, _ := splitOutlineNumber(cleanOutline(match[2]))
				headings = append(headings, outlineCandidate{number, title, "heading", len(match[1]), .82})
			}
		}
		if raw == "" || len([]rune(raw)) > 90 || strings.ContainsRune("。！？；;", []rune(raw)[len([]rune(raw))-1]) || strings.HasPrefix(raw, "|") || len(semantic) >= 260 {
			continue
		}
		number, title, level := splitOutlineNumber(raw)
		if number != "" {
			semantic = append(semantic, outlineCandidate{number, title, "semantic", level, .68})
		} else if strings.HasPrefix(strings.TrimSpace(line), "**") && strings.HasSuffix(strings.TrimSpace(line), "**") {
			semantic = append(semantic, outlineCandidate{"", title, "semantic", 2, .55})
		}
	}
	for _, entries := range [][]outlineCandidate{catalog, headings, semantic} {
		if len(entries) >= 3 {
			return entries
		}
	}
	for _, entries := range [][]outlineCandidate{catalog, headings, semantic} {
		if len(entries) > 0 {
			return entries
		}
	}
	return nil
}

type outlineReference struct{ title, normalized string }

func outlineReferences(tender []SourceFile) []outlineReference {
	var references []outlineReference
	seen := make(map[string]bool)
	for _, file := range tender {
		for _, text := range outlineTenderBreak.Split(file.Markdown, -1) {
			_, title, _ := splitOutlineNumber(cleanOutline(text))
			key := normalizeOutline(outlinePage.ReplaceAllString(title, ""))
			if size := len([]rune(key)); size >= 6 && size <= 160 && !seen[key] {
				seen[key] = true
				references = append(references, outlineReference{title, key})
			}
		}
	}
	return references
}

func matchOutlineReference(title string, references []outlineReference) string {
	size := len([]rune(title))
	if size < 6 {
		return ""
	}
	for _, reference := range references {
		otherSize := len([]rune(reference.normalized))
		if title == reference.normalized || (size >= 10 && strings.Contains(reference.normalized, title)) ||
			(otherSize >= 10 && otherSize*5 >= size*4 && strings.Contains(title, reference.normalized)) {
			return reference.title
		}
	}
	return ""
}

func readOutline(file SourceFile, references []outlineReference) OutlineFile {
	result := OutlineFile{FileID: file.ID, FileName: file.Name, Status: StatusSuccess, Items: []OutlineItem{}}
	var parents []OutlineItem
	seen := make(map[string]bool)
	for _, candidate := range outlineCandidates(file.Markdown) {
		level := min(max(1, candidate.level), len(parents)+1, 6)
		key := normalizeOutline(candidate.title)
		if len([]rune(key)) < 2 {
			continue
		}
		paths := []string{candidate.title}
		pathKey, parentID := key, ""
		if level > 1 {
			parent := parents[level-2]
			paths = append(append([]string{}, parent.PathTitles...), candidate.title)
			pathKey = parent.NormalizedPath + ">" + key
			parentID = parent.ID
		}
		if seen[pathKey] {
			continue
		}
		seen[pathKey] = true
		matched := matchOutlineReference(key, references)
		item := OutlineItem{
			ID: fmt.Sprintf("O%05d", len(result.Items)+1), Level: level, Number: candidate.number, Title: candidate.title,
			NormalizedTitle: key, NormalizedPath: pathKey, PathTitles: paths, Source: candidate.source, Confidence: candidate.confidence,
			Order: len(result.Items), ParentID: parentID, FromTender: matched != "", TenderSentence: matched,
			DuplicateGroups: []string{}, SimilarGroups: []string{},
		}
		result.Items = append(result.Items, item)
		parents = append(parents[:level-1], item)
		result.Source = candidate.source
		result.Confidence += candidate.confidence
		if matched != "" {
			result.TenderMatchedCount++
		}
	}
	result.ItemCount = len(result.Items)
	if result.ItemCount > 0 {
		result.Confidence = roundOutline(result.Confidence / float64(result.ItemCount))
	}
	return result
}

type outlineEntry struct {
	fileID string
	item   *OutlineItem
}

func buildOutlineReport(ctx context.Context, tender, bids []SourceFile) (OutlineReport, error) {
	references := outlineReferences(tender)
	result := OutlineReport{
		TenderSentenceCount: len(references), Extraction: extractionProgress{StatusSuccess, len(bids), len(bids)},
		Files: []OutlineFile{}, DuplicateGroups: []OutlineGroup{}, PairwiseSimilarities: []OutlinePair{},
	}
	for _, file := range bids {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		extracted := readOutline(file, references)
		result.TenderMatchedItemCount += extracted.TenderMatchedCount
		result.Files = append(result.Files, extracted)
	}

	byPath, byTitle := make(map[string][]outlineEntry), make(map[string][]outlineEntry)
	var pathKeys, titleKeys []string
	for i := range result.Files {
		file := &result.Files[i]
		for j := range file.Items {
			item := &file.Items[j]
			if item.FromTender {
				continue
			}
			if _, exists := byPath[item.NormalizedPath]; !exists {
				pathKeys = append(pathKeys, item.NormalizedPath)
			}
			if _, exists := byTitle[item.NormalizedTitle]; !exists {
				titleKeys = append(titleKeys, item.NormalizedTitle)
			}
			entry := outlineEntry{file.FileID, item}
			byPath[item.NormalizedPath] = append(byPath[item.NormalizedPath], entry)
			byTitle[item.NormalizedTitle] = append(byTitle[item.NormalizedTitle], entry)
		}
	}
	addGroup := func(kind, title string, score float64, entries []outlineEntry) {
		id := fmt.Sprintf("G%04d", len(result.DuplicateGroups)+1)
		group := OutlineGroup{ID: id, Type: kind, Title: title, Score: score, ItemIDs: map[string][]string{}, Paths: map[string][]string{}}
		for _, entry := range entries {
			if _, exists := group.ItemIDs[entry.fileID]; !exists {
				group.FileIDs = append(group.FileIDs, entry.fileID)
			}
			group.ItemIDs[entry.fileID] = append(group.ItemIDs[entry.fileID], entry.item.ID)
			group.Paths[entry.fileID] = append(group.Paths[entry.fileID], strings.Join(entry.item.PathTitles, " > "))
		}
		if len(group.FileIDs) < 2 {
			return
		}
		for _, entry := range entries {
			if kind == "duplicate" {
				entry.item.DuplicateGroups = append(entry.item.DuplicateGroups, id)
			} else {
				entry.item.SimilarGroups = append(entry.item.SimilarGroups, id)
			}
		}
		result.DuplicateGroups = append(result.DuplicateGroups, group)
	}
	for _, key := range pathKeys {
		entries := byPath[key]
		addGroup("duplicate", strings.Join(entries[0].item.PathTitles, " > "), 1, entries)
	}
	for _, key := range titleKeys {
		entries := byTitle[key]
		for _, entry := range entries {
			if len(entry.item.DuplicateGroups) == 0 {
				addGroup("duplicate", entries[0].item.Title, .95, entries)
				break
			}
		}
	}
	for i := range result.Files {
		left := result.Files[i]
		for j := i + 1; j < len(result.Files); j++ {
			if err := ctx.Err(); err != nil {
				return result, err
			}
			right := result.Files[j]
			for a := range left.Items {
				first := &left.Items[a]
				if first.FromTender || len(first.DuplicateGroups) > 0 {
					continue
				}
				for b := range right.Items {
					second := &right.Items[b]
					if second.FromTender || len(second.DuplicateGroups) > 0 || first.Level-second.Level > 1 || second.Level-first.Level > 1 {
						continue
					}
					score := outlineTitleSimilarity(first.NormalizedTitle, second.NormalizedTitle)
					if score >= .86 {
						addGroup("similar", first.Title, roundOutline(score), []outlineEntry{{left.FileID, first}, {right.FileID, second}})
					}
				}
			}
			result.PairwiseSimilarities = append(result.PairwiseSimilarities, compareOutlines(left, right))
		}
	}
	sort.SliceStable(result.DuplicateGroups, func(i, j int) bool {
		left, right := result.DuplicateGroups[i], result.DuplicateGroups[j]
		if left.Score == right.Score {
			return len(left.FileIDs) > len(right.FileIDs)
		}
		return left.Score > right.Score
	})
	return result, nil
}

func compareOutlines(a, b OutlineFile) OutlinePair {
	keys := func(file OutlineFile) (map[string]bool, map[string]bool, []string) {
		titles, paths := map[string]bool{}, map[string]bool{}
		var ordered []string
		for _, item := range file.Items {
			if item.FromTender {
				continue
			}
			titles[item.NormalizedTitle] = true
			paths[item.NormalizedPath] = true
			ordered = append(ordered, item.NormalizedTitle)
		}
		return titles, paths, ordered
	}
	leftTitles, leftPaths, leftOrder := keys(a)
	rightTitles, rightPaths, rightOrder := keys(b)
	sharedTitles, sharedPaths := sharedKeys(leftTitles, rightTitles), sharedKeys(leftPaths, rightPaths)
	titleOverlap := float64(sharedTitles) / float64(max(min(len(leftTitles), len(rightTitles)), 1))
	pathOverlap := float64(sharedPaths) / float64(max(min(len(leftPaths), len(rightPaths)), 1))
	orderOverlap := float64(outlineLCS(leftOrder, rightOrder)) / float64(max(len(leftOrder), len(rightOrder), 1))
	score := roundOutline(pathOverlap*.45 + titleOverlap*.35 + orderOverlap*.2)
	risk := "none"
	switch {
	case score >= .75:
		risk = "high"
	case score >= .55:
		risk = "medium"
	case score >= .35:
		risk = "low"
	}
	return OutlinePair{a.FileID, b.FileID, score, roundOutline(titleOverlap), roundOutline(pathOverlap), roundOutline(orderOverlap), max(sharedTitles, sharedPaths), risk}
}

func outlineTitleSimilarity(a, b string) float64 {
	grams := func(text string) map[string]bool {
		chars := []rune(text)
		result := make(map[string]bool)
		for pos := 1; pos < len(chars); pos++ {
			result[string(chars[pos-1:pos+1])] = true
		}
		return result
	}
	left, right := grams(a), grams(b)
	return 2 * float64(sharedKeys(left, right)) / float64(max(len(left)+len(right), 1))
}

func sharedKeys(left, right map[string]bool) int {
	count := 0
	for key := range left {
		if right[key] {
			count++
		}
	}
	return count
}

func outlineLCS(left, right []string) int {
	row := make([]int, len(right)+1)
	for _, value := range left {
		prior := 0
		for i, other := range right {
			old := row[i+1]
			if value == other {
				row[i+1] = prior + 1
			} else {
				row[i+1] = max(row[i], old)
			}
			prior = old
		}
	}
	return row[len(right)]
}

func roundOutline(value float64) float64 { return math.Round(value*100) / 100 }
