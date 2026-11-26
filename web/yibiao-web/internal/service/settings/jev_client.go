package settings

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
)

var (
	ErrJevEndpoint      = errors.New("请填写有效的公网 Jev Base URL（HTTP 或 HTTPS）")
	errJevInvalidAnswer = errors.New("Jev 未返回有效的判断结果")
)

func parseJevEndpoint(raw string) (*url.URL, error) {
	endpoint, err := url.Parse(raw)
	if err != nil || (endpoint.Scheme != "http" && endpoint.Scheme != "https") ||
		endpoint.Hostname() == "" || endpoint.User != nil || endpoint.Fragment != "" {
		return nil, ErrJevEndpoint
	}
	host := strings.TrimSuffix(strings.ToLower(endpoint.Hostname()), ".")
	if port := endpoint.Port(); port != "" {
		number, err := strconv.Atoi(port)
		if err != nil || number < 1 || number > 65535 {
			return nil, ErrJevEndpoint
		}
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		if !isPublicJevAddress(addr) {
			return nil, ErrJevEndpoint
		}
	} else if !strings.Contains(host, ".") || strings.HasSuffix(host, ".localhost") ||
		strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") {
		return nil, ErrJevEndpoint
	}
	return endpoint, nil
}

func sameJevOrigin(left, right string) bool {
	if left == right {
		return true
	}
	first, err := parseJevEndpoint(left)
	if err != nil {
		return false
	}
	second, err := parseJevEndpoint(right)
	if err != nil {
		return false
	}
	port := func(endpoint *url.URL) string {
		if configured := endpoint.Port(); configured != "" {
			return configured
		}
		if endpoint.Scheme == "https" {
			return "443"
		}
		return "80"
	}
	return first.Scheme == second.Scheme && strings.EqualFold(first.Hostname(), second.Hostname()) && port(first) == port(second)
}

var nonPublicJevRanges = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("64:ff9b::/96"),
	netip.MustParsePrefix("64:ff9b:1::/48"),
	netip.MustParsePrefix("2001::/32"),
	netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("2002::/16"),
}

func isPublicJevAddress(addr netip.Addr) bool {
	addr = addr.Unmap()
	if !addr.IsGlobalUnicast() || addr.IsPrivate() {
		return false
	}
	for _, prefix := range nonPublicJevRanges {
		if prefix.Contains(addr) {
			return false
		}
	}
	return true
}

var jevHTTPClient = &http.Client{
	Timeout: 90 * time.Second,
	// 保持密钥只发送到本次明确指定的服务。
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	Transport: &http.Transport{
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(address)
			if err != nil {
				return nil, err
			}
			addrs, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
			if err != nil {
				return nil, err
			}
			for _, addr := range addrs {
				if !isPublicJevAddress(addr) {
					return nil, ErrJevEndpoint
				}
			}
			dialer := net.Dialer{Timeout: 5 * time.Second}
			for _, addr := range addrs {
				// 直接连接已验证的 IP，避免二次 DNS 解析。请求的域名仍由 HTTP/TLS 使用。
				conn, dialErr := dialer.DialContext(ctx, network, net.JoinHostPort(addr.String(), port))
				if dialErr == nil {
					return conn, nil
				}
				err = dialErr
			}
			if err == nil {
				err = ErrJevEndpoint
			}
			return nil, err
		},
		TLSHandshakeTimeout: 10 * time.Second,
		IdleConnTimeout:     90 * time.Second,
		ForceAttemptHTTP2:   true,
	},
}

func mergeJevDraft(saved JevProvider, draft SaveJevRequest) (JevProvider, error) {
	provider := saved
	if draft.BaseURL != nil {
		provider.BaseURL = strings.TrimSpace(*draft.BaseURL)
	}
	if draft.ModelName != nil {
		provider.ModelName = strings.TrimSpace(*draft.ModelName)
	}
	if draft.APIKey != nil {
		provider.APIKey = strings.TrimSpace(*draft.APIKey)
	} else if saved.APIKey != "" && !sameJevOrigin(saved.BaseURL, provider.BaseURL) {
		return JevProvider{}, ErrJevKeyOriginChange
	}
	return provider, nil
}

// TestJev 检查设置页当前草稿的 Jev 连接。
func (s *Service) TestJev(ctx context.Context, tenantID string, draft SaveJevRequest) error {
	saved, err := s.JevProvider(ctx, tenantID)
	if err != nil {
		return errors.New("无法读取已保存的 Jev 配置")
	}
	provider, err := mergeJevDraft(saved, draft)
	if err != nil {
		return err
	}
	_, err = RequestJevNoul(ctx, provider, "本项目划分为两个独立采购包。", "本项目是否划分为多个独立采购包？")
	return err
}

// RequestJevNoul 按 Jev 协议发送一次二分类请求并校验概率。
func RequestJevNoul(ctx context.Context, provider JevProvider, state, instructions string) (float64, error) {
	return requestJevNoul(ctx, jevHTTPClient, provider, state, instructions)
}

func requestJevNoul(ctx context.Context, client *http.Client, provider JevProvider, state, instructions string) (float64, error) {
	endpoint, err := parseJevEndpoint(strings.TrimSpace(provider.BaseURL))
	if err != nil {
		return 0, err
	}
	if strings.TrimSpace(provider.ModelName) == "" {
		return 0, errors.New("请填写 Jev 模型名称")
	}
	if strings.TrimSpace(provider.APIKey) == "" {
		return 0, errors.New("请填写 Jev API Key")
	}
	type question struct {
		Instructions string `json:"instructions"`
		Type         string `json:"type"`
	}
	body, err := json.Marshal(struct {
		Model     string              `json:"model"`
		State     string              `json:"state"`
		Questions map[string]question `json:"questions"`
	}{
		Model: provider.ModelName, State: state,
		Questions: map[string]question{"result": {Instructions: instructions, Type: "noul"}},
	})
	if err != nil {
		return 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint.String(), bytes.NewReader(body))
	if err != nil {
		return 0, ErrJevEndpoint
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+provider.APIKey)
	req.Header.Set("TypeSafe-Danger-Zone-Long-Context", "true")
	res, err := client.Do(req)
	if err != nil {
		if errors.Is(err, ErrJevEndpoint) {
			return 0, ErrJevEndpoint
		}
		return 0, errors.New("Jev 连接失败，请检查服务地址和网络")
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return 0, fmt.Errorf("Jev 请求失败（HTTP %d）", res.StatusCode)
	}
	var result struct {
		Answers struct {
			Result struct {
				Noul *float64 `json:"noul"`
			} `json:"result"`
		} `json:"answers"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&result); err != nil {
		return 0, errors.New("Jev 返回的 JSON 无法读取")
	}
	probability := result.Answers.Result.Noul
	if probability == nil || *probability < 0 || *probability > 1 {
		return 0, errJevInvalidAnswer
	}
	return *probability, nil
}
