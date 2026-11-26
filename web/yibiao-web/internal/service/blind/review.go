package blind

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"

	"github.com/patrick/yibiao-web/internal/service/openxml"
)

type DocumentDump struct {
	Text   string          `json:"text"`
	Images json.RawMessage `json:"images"`
}

func (s *Service) Dump(ctx context.Context, opts InspectOptions) (DocumentDump, error) {
	var dump DocumentDump
	if s.openxml == nil {
		return dump, errors.New("Word 处理服务未启用")
	}
	profile, _, err := ResolveProfile(opts.PresetID, opts.CustomProfile)
	if err != nil {
		return dump, err
	}
	words := BuildSensitiveWords(opts.ManualWords, opts.CredentialWords, opts.UseCredentialWords, profileKeywords(profile)...)
	output, err := os.CreateTemp("", "blind-dump-*.json")
	if err != nil {
		return dump, err
	}
	_ = output.Close()
	defer os.Remove(output.Name())
	const remoteFile = "blind-check-source.docx"
	const resultFile = "blind-check-dump.json"
	result, err := s.openxml.ExecuteWithFiles(ctx, map[string]any{
		"action": "blind-check-dump", "source": remoteFile, "profile": profile, "sensitive_words": words,
	}, openxml.ExecuteOptions{
		Files:           map[string]string{remoteFile: opts.DocxPath},
		CollectJobFiles: map[string]string{resultFile: output.Name()},
	})
	if err != nil {
		return dump, err
	}
	if !result.OK {
		return dump, fmt.Errorf("读取标书结构失败: %s", result.Error)
	}
	raw, err := os.ReadFile(output.Name())
	if err != nil {
		return dump, err
	}
	err = json.Unmarshal(raw, &dump)
	return dump, err
}
