package duplicate

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"io"
	"path/filepath"
	"sort"
	"strings"
)

type ImageLocation struct {
	Index            int    `json:"image_index"`
	Directory        string `json:"directory"`
	PreviousSentence string `json:"previous_sentence"`
}

type ImageItem struct {
	ID          string                     `json:"id"`
	Hash        string                     `json:"hash"`
	PreviewURL  string                     `json:"preview_url"`
	FileIDs     []string                   `json:"file_ids"`
	Occurrences map[string]int             `json:"occurrences"`
	Locations   map[string][]ImageLocation `json:"locations"`
}

type ImageFile struct {
	FileID      string `json:"file_id"`
	FileName    string `json:"file_name"`
	Status      string `json:"status"`
	Count       int    `json:"image_count"`
	UniqueCount int    `json:"unique_image_count"`
	Error       string `json:"error,omitempty"`
}

type ImageReport struct {
	Extraction      extractionProgress `json:"extraction"`
	Files           []ImageFile        `json:"files"`
	TotalCount      int                `json:"totalImageCount"`
	DuplicateImages []ImageItem        `json:"duplicateImages"`
}

type imageOccurrence struct {
	hash, preview string
	location      ImageLocation
}

func compareImages(ctx context.Context, files []SourceFile) (ImageReport, error) {
	report := ImageReport{
		Extraction: extractionProgress{Status: StatusSuccess, Total: len(files)},
		Files:      []ImageFile{}, DuplicateImages: []ImageItem{},
	}
	byHash := map[string]*ImageItem{}
	var ordered []string
	for _, input := range files {
		if err := ctx.Err(); err != nil {
			return report, err
		}
		result := ImageFile{FileID: input.ID, FileName: input.Name, Status: StatusSuccess}
		entries, err := fileImages(ctx, input)
		if err != nil {
			result.Status, result.Error = StatusError, err.Error()
			report.Extraction.Status = StatusError
		}
		local := make(map[string]bool)
		for _, entry := range entries {
			if entry.hash == "" {
				continue
			}
			item := byHash[entry.hash]
			if item == nil {
				item = &ImageItem{Hash: entry.hash, PreviewURL: entry.preview, Occurrences: map[string]int{}, Locations: map[string][]ImageLocation{}}
				byHash[entry.hash] = item
				ordered = append(ordered, entry.hash)
			}
			if !local[entry.hash] {
				item.FileIDs = append(item.FileIDs, input.ID)
				local[entry.hash] = true
			}
			item.Occurrences[input.ID]++
			item.Locations[input.ID] = append(item.Locations[input.ID], entry.location)
		}
		result.Count, result.UniqueCount = len(entries), len(local)
		report.TotalCount += result.Count
		report.Extraction.Completed++
		report.Files = append(report.Files, result)
	}
	for _, key := range ordered {
		if item := byHash[key]; len(item.FileIDs) > 1 {
			report.DuplicateImages = append(report.DuplicateImages, *item)
		}
	}
	sort.SliceStable(report.DuplicateImages, func(i, j int) bool {
		first, second := report.DuplicateImages[i], report.DuplicateImages[j]
		if len(first.FileIDs) != len(second.FileIDs) {
			return len(first.FileIDs) > len(second.FileIDs)
		}
		return imageOccurrenceCount(first) > imageOccurrenceCount(second)
	})
	for i := range report.DuplicateImages {
		report.DuplicateImages[i].ID = fmt.Sprintf("I%06d", i+1)
	}
	return report, nil
}

func imageOccurrenceCount(item ImageItem) int {
	count := 0
	for _, n := range item.Occurrences {
		count += n
	}
	return count
}

func fileImages(ctx context.Context, input SourceFile) ([]imageOccurrence, error) {
	filePath := input.ImagePath
	if filePath == "" {
		filePath = input.Path
	}
	switch strings.ToLower(filepath.Ext(filePath)) {
	case ".docx":
		return docxImages(ctx, filePath)
	case ".pdf":
		return pdfImages(ctx, filePath)
	default:
		return nil, nil
	}
}

func newImageOccurrence(reader io.Reader, location ImageLocation) imageOccurrence {
	const previewLimit = 12 << 20
	data, err := io.ReadAll(io.LimitReader(reader, previewLimit+1))
	if err != nil || len(data) == 0 {
		return imageOccurrence{location: location}
	}
	hasher := sha256.New()
	_, _ = hasher.Write(data)
	if len(data) > previewLimit {
		if _, err := io.Copy(hasher, reader); err != nil {
			return imageOccurrence{location: location}
		}
		return imageOccurrence{hash: hex.EncodeToString(hasher.Sum(nil)), location: location}
	}
	return imageOccurrence{hash: hex.EncodeToString(hasher.Sum(nil)), preview: imageThumbnail(data), location: location}
}

func imageThumbnail(data []byte) string {
	config, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || config.Width <= 0 || config.Height <= 0 || int64(config.Width)*int64(config.Height) > 40_000_000 {
		return ""
	}
	source, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return ""
	}
	const maxSide = 128
	bounds := source.Bounds()
	width, height := bounds.Dx(), bounds.Dy()
	scale := max(width, height, maxSide)
	thumbWidth, thumbHeight := max(width*maxSide/scale, 1), max(height*maxSide/scale, 1)
	thumb := image.NewNRGBA(image.Rect(0, 0, thumbWidth, thumbHeight))
	for y := range thumbHeight {
		for x := range thumbWidth {
			thumb.Set(x, y, source.At(bounds.Min.X+x*width/thumbWidth, bounds.Min.Y+y*height/thumbHeight))
		}
	}
	var output bytes.Buffer
	if png.Encode(&output, thumb) != nil {
		return ""
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(output.Bytes())
}
