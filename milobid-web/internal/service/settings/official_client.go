package settings

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/mail"
	"net/url"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

const (
	officialOrigin               = "https://v3.yibiao.pro"
	officialAccountPath          = "/qhp-yibiao"
	officialOpenPath             = "/anonymous/yibiao/open"
	officialKeyName              = "标书工作台开源版"
	officialAnonymousTokenTTL    = 15 * time.Minute
	officialAnonymousRefreshLead = 3 * time.Minute
)

type officialClient struct {
	origin    string
	http      *http.Client
	modelHTTP *http.Client
	now       func() time.Time
}

func newOfficialClient(origin string) (*officialClient, error) {
	if origin == "" {
		origin = officialOrigin
	}
	parsed, err := url.Parse(strings.TrimSpace(origin))
	if err != nil || parsed.Hostname() == "" || (parsed.Path != "" && parsed.Path != "/") ||
		parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || parsed.ForceQuery ||
		(parsed.Scheme != "http" && parsed.Scheme != "https") {
		return nil, errors.New("官方账号服务地址必须是有效的 HTTP(S) origin")
	}
	origin = parsed.Scheme + "://" + parsed.Host
	redirect := func(req *http.Request, prior []*http.Request) error {
		if len(prior) >= 5 || !strings.EqualFold(req.URL.Scheme, parsed.Scheme) ||
			!strings.EqualFold(req.URL.Host, parsed.Host) || req.URL.User != nil ||
			req.Method != prior[0].Method {
			return http.ErrUseLastResponse
		}
		return nil
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.ResponseHeaderTimeout = 90 * time.Second
	return &officialClient{
		origin: origin, now: time.Now,
		http:      &http.Client{Timeout: 15 * time.Second, CheckRedirect: redirect},
		modelHTTP: &http.Client{Transport: transport, CheckRedirect: redirect},
	}, nil
}

func normalizeOfficialEmail(email string) (string, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	address, err := mail.ParseAddress(email)
	if err != nil || address.Address != email || len(email) > 254 {
		return "", errors.New("请填写有效的邮箱地址")
	}
	return email, nil
}

func (o *officialClient) sendEmailCode(ctx context.Context, email, purpose string) error {
	email, err := normalizeOfficialEmail(email)
	if err != nil {
		return err
	}
	return o.request(ctx, http.MethodPost, officialOpenPath+"/email-codes", nil,
		map[string]string{"email": email, "purpose": purpose}, nil)
}

type officialTokenResponse struct {
	Token       string `json:"token"`
	TokenHeader string `json:"tokenHeader"`
}

func (o *officialClient) acceptToken(session *officialSession, response officialTokenResponse) error {
	var claims jwt.RegisteredClaims
	parser := jwt.NewParser()
	_, _, err := parser.ParseUnverified(response.Token, &claims)
	if err != nil || claims.ExpiresAt == nil || !claims.ExpiresAt.After(o.now()) {
		return errors.New("官方账号服务未返回有效的登录会话")
	}
	prefix := strings.TrimSpace(response.TokenHeader)
	if prefix == "" {
		prefix = "Bearer"
	}
	for _, character := range prefix {
		if !(character >= 'A' && character <= 'Z' || character >= 'a' && character <= 'z' || character == '-') {
			return errors.New("官方账号会话格式无效")
		}
	}
	session.Token, session.HeaderPrefix = response.Token, prefix
	session.ExpiresAt, session.RefreshedAt = claims.ExpiresAt.Time, o.now()
	return nil
}

func (o *officialClient) emailSession(ctx context.Context, previous *officialSession, email, code string) (*officialSession, error) {
	email, err := normalizeOfficialEmail(email)
	if err != nil {
		return nil, err
	}
	code = strings.TrimSpace(code)
	if code == "" || len(code) > 32 {
		return nil, errors.New("请填写邮箱验证码")
	}
	endpoint := officialOpenPath + "/email/login"
	if previous != nil {
		endpoint = officialOpenPath + "/email/bind"
	}
	var token officialTokenResponse
	if err := o.request(ctx, http.MethodPost, endpoint, previous,
		map[string]string{"email": email, "code": code}, &token); err != nil {
		return nil, err
	}
	session := &officialSession{State: OfficialAccountState{
		Status: "signed-in", IdentityType: new("email"), Email: &email, Sources: []OfficialSource{},
	}}
	if err := o.acceptToken(session, token); err != nil {
		return nil, err
	}
	return session, nil
}

func (o *officialClient) loginAnonymous(ctx context.Context, clientID string, session *officialSession) error {
	var token string
	if err := o.request(ctx, http.MethodPost, officialOpenPath+"/clients/login", nil,
		map[string]string{"clientId": clientID}, &token); err != nil {
		return err
	}
	return o.acceptAnonymousToken(session, token)
}

func (o *officialClient) acceptAnonymousToken(session *officialSession, token string) error {
	if token == "" || strings.ContainsAny(token, " \t\r\n") {
		return errors.New("官方账号服务未返回有效的匿名会话")
	}
	session.Token, session.RefreshedAt = token, o.now()
	session.ExpiresAt = session.RefreshedAt.Add(officialAnonymousTokenTTL)
	return nil
}

func (o *officialClient) refresh(ctx context.Context, session *officialSession) error {
	remaining := session.ExpiresAt.Sub(o.now())
	if session.isAnonymous() {
		if remaining <= officialAnonymousRefreshLead {
			var token string
			if err := o.request(ctx, http.MethodPost, officialOpenPath+"/tokens/refresh", session, nil, &token); err != nil {
				return err
			}
			if err := o.acceptAnonymousToken(session, token); err != nil {
				return err
			}
		}
	} else if o.now().Sub(session.RefreshedAt) >= time.Hour || remaining <= 5*time.Minute {
		var token officialTokenResponse
		if err := o.request(ctx, http.MethodGet, "/openUser/refresh-token", session, nil, &token); err != nil {
			return err
		}
		if err := o.acceptToken(session, token); err != nil {
			return err
		}
	}
	if err := o.refreshAccount(ctx, session); err != nil {
		return err
	}
	if session.ModelKey == "" {
		if err := o.syncAPIKey(ctx, session); err != nil {
			if errors.Is(err, ErrOfficialLoginRequired) {
				return err
			}
			session.State.Error = "已登录，但暂时无法获取官方模型 API Key"
			return nil
		}
	}
	session.State.Error = ""
	return nil
}

func (o *officialClient) refreshAccount(ctx context.Context, session *officialSession) error {
	var account *struct {
		ID      json.RawMessage `json:"accountId"`
		Points  json.RawMessage `json:"availablePoint"`
		Sources []struct {
			ID       json.RawMessage `json:"sourceAccountId"`
			MergedTo json.RawMessage `json:"mergedToAccountId"`
		} `json:"sources"`
	}
	if err := o.request(ctx, http.MethodGet, officialOpenPath+"/account", session, nil, &account); err != nil {
		return err
	}
	if account == nil {
		return errors.New("官方账号服务返回结果不完整")
	}
	session.State.AccountID, session.State.AvailablePoint = officialNumberText(account.ID), officialNumberText(account.Points)
	session.State.Sources = []OfficialSource{}
	for _, source := range account.Sources {
		if id := officialNumberText(source.ID); id != nil {
			session.State.Sources = append(session.State.Sources, OfficialSource{ID: *id, Merged: officialNumberText(source.MergedTo) != nil})
		}
	}
	return nil
}

func officialNumberText(value json.RawMessage) *string {
	if len(value) == 0 || string(value) == "null" {
		return nil
	}
	var text string
	if json.Unmarshal(value, &text) == nil {
		return &text
	}
	var n json.Number
	if json.Unmarshal(value, &n) == nil {
		return new(n.String())
	}
	return nil
}

type officialModelKey struct {
	Name    string `json:"name"`
	Status  string `json:"status"`
	Expires string `json:"expireTime"`
	Value   string `json:"keyValue"`
}

func (o *officialClient) syncAPIKey(ctx context.Context, session *officialSession) error {
	var existing []officialModelKey
	listPath := "/yibiao/api-keys"
	if session.isAnonymous() {
		listPath = officialOpenPath + "/api-keys"
	}
	if err := o.request(ctx, http.MethodGet, listPath, session, nil, &existing); err != nil {
		return err
	}
	if existing == nil {
		return errors.New("官方账号服务未返回模型 API Key 列表")
	}
	for _, key := range existing {
		if key.Name != officialKeyName || key.Status != "ACTIVE" || strings.TrimSpace(key.Value) == "" {
			continue
		}
		if key.Expires != "" {
			shanghai := time.FixedZone("Asia/Shanghai", 8*60*60)
			expires, err := time.ParseInLocation("2006-01-02 15:04:05", key.Expires, shanghai)
			if err != nil || !expires.After(o.now()) {
				continue
			}
		}
		session.ModelKey = key.Value
		return nil
	}
	var created officialModelKey
	if err := o.request(ctx, http.MethodPost, officialOpenPath+"/api-keys", session, map[string]string{"name": officialKeyName}, &created); err != nil {
		return err
	}
	if strings.TrimSpace(created.Value) == "" {
		return errors.New("官方账号服务未返回模型 API Key")
	}
	session.ModelKey = created.Value
	return nil
}

func (o *officialClient) request(ctx context.Context, method, path string, session *officialSession, body, result any) error {
	var input io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		input = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, o.origin+officialAccountPath+path, input)
	if err != nil {
		return errors.New("无法构造官方账号请求")
	}
	req.Header.Set("Content-Type", "application/json")
	if session != nil {
		if session.isAnonymous() {
			req.Header.Set("X-Yibiao-Open-Token", session.Token)
		} else {
			req.Header.Set("Authorization", session.HeaderPrefix+" "+session.Token)
		}
	}
	response, err := o.http.Do(req)
	if err != nil {
		return errors.New("暂时无法连接官方账号服务，请稍后重试")
	}
	defer response.Body.Close()
	if session != nil && response.StatusCode == http.StatusUnauthorized {
		return ErrOfficialLoginRequired
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return fmt.Errorf("官方账号请求失败（HTTP %d）", response.StatusCode)
	}
	var envelope struct {
		Code *int            `json:"code"`
		Data json.RawMessage `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&envelope); err != nil ||
		envelope.Code == nil {
		return errors.New("官方账号服务返回格式异常")
	}
	if *envelope.Code != 0 && *envelope.Code != 200 {
		return fmt.Errorf("官方账号请求未成功（%d）", *envelope.Code)
	}
	if result != nil && (len(envelope.Data) == 0 || json.Unmarshal(envelope.Data, result) != nil) {
		return errors.New("官方账号服务返回结果不完整")
	}
	return nil
}
