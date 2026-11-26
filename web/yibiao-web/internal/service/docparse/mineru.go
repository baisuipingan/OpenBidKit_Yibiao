package docparse

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
)

const (
	LocalParser          = "local"
	MinerUAgentParser    = "mineru-agent-api"
	MinerUAccurateParser = "mineru-accurate-api"
)

const (
	minerUBaseURL       = "https://mineru.net"
	agentCreatePath     = "/api/v1/agent/parse/file"
	agentPollPath       = "/api/v1/agent/parse/"
	accurateCreatePath  = "/api/v4/file-urls/batch"
	accuratePollPath    = "/api/v4/extract-results/batch/"
	minerUJSONLimit     = 1 << 20
	minerUMarkdownLimit = 32 << 20
	minerUArchiveLimit  = 128 << 20
)

var minerUBlockImages = regexp.MustCompile(`(?is)<img\b[^>]*>`)
var minerUInlineImages = regexp.MustCompile(`!\[[^\]\r\n]*\]\((?:<[^>\r\n]*>|[^)\s]+)(?:\s+"[^"\r\n]*")?\)`)
var minerUBlankLines = regexp.MustCompile(`\n{3,}`)

func NormalizeParser(provider string) string {
	switch strings.TrimSpace(provider) {
	case MinerUAgentParser:
		return MinerUAgentParser
	case "mineru", MinerUAccurateParser:
		return MinerUAccurateParser
	default:
		return LocalParser
	}
}

// ParserForFile matches the desktop extension fallback before any network requests.
func ParserForFile(provider, file string) (string, error) {
	provider = NormalizeParser(provider)
	if provider == LocalParser {
		return LocalParser, nil
	}
	ext := strings.ToLower(filepath.Ext(file))
	switch ext {
	case ".pdf", ".doc", ".docx", ".ppt", ".pptx", ".png", ".jpg", ".jpeg", ".jp2", ".webp", ".gif", ".bmp":
		return provider, nil
	case ".html":
		if provider == MinerUAccurateParser {
			return provider, nil
		}
	case ".txt", ".md", ".markdown", ".wps", ".xls", ".xlsx":
		return LocalParser, nil
	}
	return "", fmt.Errorf("当前%s不支持文件格式 %s", minerULabel(provider), ext)
}

func minerULabel(provider string) string {
	if provider == MinerUAccurateParser {
		return "MinerU 精准解析 API"
	}
	return "MinerU-Agent 轻量解析 API"
}

// ParseMinerU runs the selected official protocol using the caller's outbound transport.
func ParseMinerU(ctx context.Context, client *http.Client, provider, file, token string) (*Result, error) {
	return minerUParser{client: client, baseURL: minerUBaseURL}.parse(ctx, provider, file, token)
}

type minerUParser struct {
	client       *http.Client
	baseURL      string
	pollInterval time.Duration // fixture override
}

type minerUEnvelope[T any] struct {
	Code *int `json:"code"`
	Data T    `json:"data"`
}

type minerUResult struct {
	State       string `json:"state"`
	FileName    string `json:"file_name"`
	DataID      string `json:"data_id"`
	MarkdownURL string `json:"markdown_url"`
	ZipURL      string `json:"full_zip_url"`
}

func (p minerUParser) parse(ctx context.Context, provider, file, token string) (*Result, error) {
	accurate := provider == MinerUAccurateParser
	if accurate && strings.TrimSpace(token) == "" {
		return nil, errors.New("请先在设置中填写 MinerU Token")
	}
	timeout, interval := 5*time.Minute, 3*time.Second
	if accurate {
		timeout, interval = 10*time.Minute, 5*time.Second
	}
	if p.pollInterval > 0 {
		interval = p.pollInterval
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	name := filepath.Base(file)
	metadata := map[string]any{
		"language": "ch", "enable_table": true, "enable_formula": true,
	}
	createPath, pollPath := agentCreatePath, agentPollPath
	dataID := ""
	if accurate {
		dataID = uuid.NewString()
		metadata["files"] = []map[string]any{{"name": name, "data_id": dataID, "is_ocr": true}}
		metadata["model_version"] = "vlm"
		createPath, pollPath = accurateCreatePath, accuratePollPath
	} else {
		token = ""
		metadata["file_name"], metadata["is_ocr"] = name, true
	}

	var created minerUEnvelope[struct {
		TaskID   string   `json:"task_id"`
		FileURL  string   `json:"file_url"`
		BatchID  string   `json:"batch_id"`
		FileURLs []string `json:"file_urls"`
	}]
	data, err := json.Marshal(metadata)
	if err != nil {
		return nil, err
	}
	if err := p.control(ctx, http.MethodPost, createPath, token, data, &created); err != nil {
		return nil, fmt.Errorf("申请 %s 上传链接失败：%w", minerULabel(provider), err)
	}
	if err := checkMinerUCode(created.Code); err != nil {
		return nil, fmt.Errorf("申请 %s 上传链接失败：%w", minerULabel(provider), err)
	}
	id, uploadURL := created.Data.TaskID, created.Data.FileURL
	if accurate {
		id = created.Data.BatchID
		if len(created.Data.FileURLs) == 1 {
			uploadURL = created.Data.FileURLs[0]
		} else {
			uploadURL = ""
		}
	}
	if id == "" || strings.ContainsAny(id, "/\\?#") || id == "." || id == ".." || uploadURL == "" {
		return nil, errors.New("MinerU 响应缺少有效任务编号或上传链接")
	}
	if err := p.upload(ctx, uploadURL, file); err != nil {
		return nil, fmt.Errorf("MinerU 上传失败：%w", err)
	}
	item, err := p.poll(ctx, pollPath+url.PathEscape(id), token, name, dataID, interval)
	if err != nil {
		return nil, fmt.Errorf("%s 解析失败：%w", minerULabel(provider), err)
	}
	if accurate {
		if item.ZipURL == "" {
			return nil, errors.New("MinerU 精准解析完成但未返回 ZIP 链接")
		}
		data, err = p.download(ctx, item.ZipURL, minerUArchiveLimit)
		if err == nil {
			data, err = minerUMarkdownFromZip(data)
		}
	} else {
		if item.MarkdownURL == "" {
			return nil, errors.New("MinerU-Agent 解析完成但未返回 Markdown 链接")
		}
		data, err = p.download(ctx, item.MarkdownURL, minerUMarkdownLimit)
	}
	if err != nil {
		return nil, fmt.Errorf("读取 %s 结果失败：%w", minerULabel(provider), err)
	}
	markdown := minerUBlockImages.ReplaceAllString(string(data), "")
	markdown = minerUInlineImages.ReplaceAllString(markdown, "")
	markdown = strings.TrimSpace(minerUBlankLines.ReplaceAllString(markdown, "\n\n"))
	if markdown == "" {
		return nil, errors.New("MinerU 未返回可用的 Markdown 正文")
	}
	return &Result{Markdown: markdown, ParserLabel: minerULabel(provider)}, nil
}

func (p minerUParser) poll(ctx context.Context, endpoint, token, name, dataID string, interval time.Duration) (minerUResult, error) {
	for {
		var reply minerUEnvelope[struct {
			minerUResult
			Items []minerUResult `json:"extract_result"`
		}]
		if err := p.control(ctx, http.MethodGet, endpoint, token, nil, &reply); err != nil {
			return minerUResult{}, fmt.Errorf("查询任务失败：%w", err)
		}
		if err := checkMinerUCode(reply.Code); err != nil {
			return minerUResult{}, fmt.Errorf("查询任务失败：%w", err)
		}
		item := reply.Data.minerUResult
		if dataID != "" {
			item = minerUResult{}
			for _, candidate := range reply.Data.Items {
				if candidate.DataID == dataID ||
					(candidate.DataID == "" && candidate.FileName == name) {
					item = candidate
					break
				}
			}
			if item.State == "" && len(reply.Data.Items) == 1 &&
				reply.Data.Items[0].DataID == "" && reply.Data.Items[0].FileName == "" {
				item = reply.Data.Items[0]
			}
		}
		switch item.State {
		case "done":
			return item, nil
		case "failed":
			return minerUResult{}, errors.New("服务报告解析失败")
		}
		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return minerUResult{}, minerURequestError(ctx)
		case <-timer.C:
		}
	}
}

func (p minerUParser) control(ctx context.Context, method, endpoint, token string, data []byte, output any) error {
	req, err := http.NewRequestWithContext(ctx, method, p.baseURL+endpoint, bytes.NewReader(data))
	if err != nil {
		return errors.New("MinerU 请求地址无效")
	}
	if data != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Accept", "*/*")
	}
	response, err := p.do(req)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	raw, err := readMinerUData(response.Body, minerUJSONLimit)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(raw, output); err != nil {
		return errors.New("服务未返回有效 JSON")
	}
	return nil
}

func (p minerUParser) upload(ctx context.Context, endpoint, file string) error {
	input, err := os.Open(file)
	if err != nil {
		return errors.New("无法打开源文件")
	}
	defer input.Close()
	info, err := input.Stat()
	if err != nil {
		return errors.New("无法读取源文件大小")
	}
	req, err := p.transferRequest(ctx, http.MethodPut, endpoint, input)
	if err != nil {
		return err
	}
	req.ContentLength = info.Size()
	response, err := p.do(req)
	if err != nil {
		return err
	}
	return response.Body.Close()
}

func (p minerUParser) download(ctx context.Context, endpoint string, limit int64) ([]byte, error) {
	req, err := p.transferRequest(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	response, err := p.do(req)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	return readMinerUData(response.Body, limit)
}

func (p minerUParser) transferRequest(ctx context.Context, method, endpoint string, body io.Reader) (*http.Request, error) {
	target, err := url.Parse(endpoint)
	if err != nil || target.Scheme != "https" ||
		target.Hostname() == "" || target.User != nil || target.Fragment != "" {
		return nil, errors.New("MinerU 返回了无效的文件地址")
	}
	req, err := http.NewRequestWithContext(ctx, method, target.String(), body)
	if err != nil {
		return nil, errors.New("MinerU 返回了无效的文件地址")
	}
	return req, nil
}

func (p minerUParser) do(req *http.Request) (*http.Response, error) {
	response, err := p.client.Do(req)
	if err != nil {
		// A net/http error can contain credentials from a signed transfer URL.
		return nil, minerURequestError(req.Context())
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		response.Body.Close()
		return nil, fmt.Errorf("HTTP %d", response.StatusCode)
	}
	return response, nil
}

func minerURequestError(ctx context.Context) error {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return errors.New("MinerU 请求或轮询超时")
	}
	if errors.Is(ctx.Err(), context.Canceled) {
		return errors.New("MinerU 解析已取消")
	}
	return errors.New("无法连接 MinerU 服务")
}

func readMinerUData(reader io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(reader, limit+1))
	if err != nil {
		return nil, errors.New("MinerU 响应读取失败")
	}
	if int64(len(data)) > limit {
		return nil, errors.New("MinerU 结果超过大小限制")
	}
	return data, nil
}

func checkMinerUCode(code *int) error {
	if code == nil {
		return errors.New("服务响应缺少状态码")
	}
	if *code != 0 {
		return fmt.Errorf("服务返回错误码 %d", *code)
	}
	return nil
}

func minerUMarkdownFromZip(data []byte) ([]byte, error) {
	archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, errors.New("MinerU 未返回有效 ZIP")
	}
	var markdown *zip.File
	for _, file := range archive.File {
		name := strings.ToLower(path.Base(strings.ReplaceAll(file.Name, "\\", "/")))
		if file.FileInfo().IsDir() || file.Mode()&os.ModeSymlink != 0 {
			continue
		}
		if name == "full.md" {
			markdown = file
			break
		}
		if markdown == nil && strings.HasSuffix(name, ".md") {
			markdown = file
		}
	}
	if markdown == nil {
		return nil, errors.New("MinerU ZIP 中未找到 Markdown 文件")
	}
	if markdown.UncompressedSize64 > minerUMarkdownLimit {
		return nil, errors.New("MinerU Markdown 超过大小限制")
	}
	reader, err := markdown.Open()
	if err != nil {
		return nil, errors.New("无法读取 MinerU ZIP 内容")
	}
	defer reader.Close()
	return readMinerUData(reader, minerUMarkdownLimit)
}
