// Package quota reads provider accounts independently of local cost estimates.
package quota

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"marro/core/internal/i18n"
	"marro/core/internal/jsonc"
)

type Reading struct {
	ObservedAt  int64    `json:"observedAt,omitempty"`
	Diagnostics []string `json:"diagnostics,omitempty"`
	Source      string   `json:"source"`
	Error       string   `json:"error,omitempty"`
	Metrics     []Metric `json:"metrics,omitempty"`
}
type Metric struct {
	Label         string  `json:"label"`
	Value         float64 `json:"value"`
	Unit          string  `json:"unit"`
	Reset         int64   `json:"reset,omitempty"`
	WindowSeconds int64   `json:"windowSeconds,omitempty"`
}

// SessionProvider maps recorded routes to the local accounts Read can query.
// A model name alone cannot identify the account behind a proxy.
func SessionProvider(agent, provider string) string {
	provider = strings.ToLower(strings.TrimSpace(provider))
	// Antigravity records the underlying model vendor, even for Claude and GPT.
	if agent == "agy" && (provider == "google" || provider == "anthropic" || provider == "openai") {
		return "agy"
	}
	switch provider {
	case "opencode-go":
		return "go"
	case "opencode", "opencode-zen":
		return "zen"
	case "deepseek":
		return "deepseek"
	case "openai-codex", "codex":
		return "codex"
	case "openai":
		if agent == "codex" {
			return "codex"
		}
	case "anthropic", "claude":
		if agent == "claude" {
			return "claude"
		}
	case "google-antigravity", "antigravity", "agy":
		return "agy"
	}
	return ""
}

func Read(provider, key, dir string) Reading {
	r := Reading{}
	switch provider {
	case "codex":
		r.codex()
	case "agy":
		r.agy()
	case "claude":
		r.claude(dir)
	case "go", "zen", "deepseek":
		key, r.Source = credential(provider, strings.TrimSpace(key))
		if key == "" {
			r.Error = i18n.Text("未配置 API Key", "No API key configured")
			break
		}
		r.api(provider, key)
	default:
		r.Error = i18n.Text("不支持的服务商", "Unsupported provider")
	}
	if len(r.Metrics) == 0 && r.Error == "" {
		r.Error = i18n.Text("账户未返回可用额度", "No quota returned for this account")
	}
	if r.Error == "" && r.ObservedAt == 0 {
		r.ObservedAt = time.Now().Unix()
	}
	return r
}

func credential(provider, key string) (string, string) {
	if key != "" {
		return key, i18n.Text("钥匙串", "Keychain")
	}
	vars := map[string][]string{"go": {"OPENCODE_GO_API_KEY", "OPENCODE_READ_KEY", "OPENCODE_API_KEY"}, "zen": {"OPENCODE_ZEN_API_KEY", "OPENCODE_READ_KEY", "OPENCODE_API_KEY"}, "deepseek": {"DEEPSEEK_API_KEY"}}
	for _, name := range vars[provider] {
		if v := strings.TrimSpace(os.Getenv(name)); v != "" {
			return v, name
		}
	}
	id := map[string]string{"go": "opencode-go", "zen": "opencode", "deepseek": "deepseek"}[provider]
	home, _ := os.UserHomeDir()
	var config string
	// OpenCode uses XDG paths on macOS too.
	if os.Getenv("XDG_CONFIG_HOME") != "" {
		config = os.Getenv("XDG_CONFIG_HOME")
	} else {
		config = filepath.Join(home, ".config")
	}
	root := filepath.Join(config, "opencode")
	for _, p := range []string{os.Getenv("OPENCODE_CONFIG"), filepath.Join(root, "opencode.jsonc"), filepath.Join(root, "opencode.json")} {
		if p == "" {
			continue
		}
		data, e := os.ReadFile(p)
		if e != nil {
			continue
		}
		var cfg struct {
			Provider map[string]struct {
				Options struct{ APIKey, BaseURL string }
			}
		}
		if json.Unmarshal(jsonc.Strip(data), &cfg) != nil {
			continue
		}
		opt := cfg.Provider[id].Options
		if opt.BaseURL != "" {
			u, err := url.Parse(opt.BaseURL)
			if err != nil || u.Scheme != "https" || u.Hostname() != map[string]string{"go": "opencode.ai", "zen": "opencode.ai", "deepseek": "api.deepseek.com"}[provider] {
				return "", i18n.Text("自定义网关", "Custom gateway")
			}
		}
		v := strings.TrimSpace(opt.APIKey)
		if strings.HasPrefix(v, "{env:") && strings.HasSuffix(v, "}") {
			v = os.Getenv(v[5 : len(v)-1])
		}
		if v != "" && !strings.HasPrefix(v, "{") {
			return v, i18n.Text("OpenCode 配置", "OpenCode settings")
		}
	}
	data := os.Getenv("XDG_DATA_HOME")
	if data == "" {
		data = filepath.Join(home, ".local", "share")
	}
	raw, _ := os.ReadFile(filepath.Join(data, "opencode", "auth.json"))
	var auth map[string]struct{ Type, Key string }
	if json.Unmarshal(raw, &auth) == nil && auth[id].Type == "api" {
		return auth[id].Key, i18n.Text("OpenCode 登录", "OpenCode login")
	}
	return "", ""
}

var client = &http.Client{Timeout: 9 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

type object map[string]any

func (o object) obj(key string) object { v, _ := o[key].(map[string]any); return v }
func number(v any) (float64, bool) {
	var s string
	switch n := v.(type) {
	case json.Number:
		s = n.String()
	case string:
		s = n
	default:
		return 0, false
	}
	f, e := strconv.ParseFloat(s, 64)
	return f, e == nil && !math.IsNaN(f) && !math.IsInf(f, 0)
}
func timestamp(v any) int64 {
	if n, ok := number(v); ok {
		if n > 1e12 {
			n /= 1000
		}
		return int64(n)
	}
	s, _ := v.(string)
	t, e := time.Parse(time.RFC3339, s)
	if e != nil {
		return 0
	}
	return t.Unix()
}
func decode(raw []byte) object {
	var o object
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if d.Decode(&o) != nil {
		return nil
	}
	return o
}
func (r *Reading) api(provider, key string) {
	if strings.HasPrefix(strings.ToLower(key), "bearer ") || strings.ContainsAny(key, "\r\n\t \"'") {
		r.Error = i18n.Text("密钥格式异常，请只填写 API Key，去掉 Bearer、引号和空格", "Enter the API key without Bearer, quotes or spaces")
		return
	}
	paths := map[string][]string{
		"go":       {"https://opencode.ai/inference/go/v1/usage", "https://opencode.ai/console/api/go/status", "https://opencode.ai/zen/go/v1/usage"},
		"zen":      {"https://opencode.ai/console/api/billing/status"},
		"deepseek": {"https://api.deepseek.com/user/balance"}}
	var hints []string
	for _, path := range paths[provider] {
		req, _ := http.NewRequest("GET", path, nil)
		req.Header.Set("Authorization", "Bearer "+key)
		req.Header.Set("Accept", "application/json")
		res, err := client.Do(req)
		if err != nil {
			message := i18n.Text("网络异常，请检查连接与代理", "Check your network and proxy")
			var dns *net.DNSError
			var cert *tls.CertificateVerificationError
			switch {
			case errors.Is(err, context.DeadlineExceeded):
				message = i18n.Text("请求超时，请检查连接与代理", "Request timed out. Check your network and proxy")
			case errors.As(err, &dns):
				message = i18n.Text("无法解析服务商域名，请检查 DNS", "Could not resolve provider hostname. Check DNS")
			case errors.As(err, &cert):
				message = i18n.Text("TLS 证书验证失败，请检查网络", "TLS certificate validation failed. Check your network")
			}
			r.Error = message
			r.Diagnostics = append(r.Diagnostics, req.URL.Host+req.URL.Path+i18n.Text(" · 网络错误", " · Network error"))
			return
		}
		body, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
		res.Body.Close()
		if res.StatusCode == 200 && err == nil {
			r.parseAPI(provider, decode(body))
			if len(r.Metrics) > 0 {
				r.Diagnostics = nil
				return
			}
		}
		reason, hint := responseFailure(req.URL, res, body, err)
		r.Diagnostics = append(r.Diagnostics, "HTTP "+strconv.Itoa(res.StatusCode)+" · "+req.URL.Path+" · "+reason)
		if !slices.Contains(hints, hint) {
			hints = append(hints, hint)
		}
		if res.StatusCode == 429 {
			break
		}
	}
	r.Error = strings.Join(hints, i18n.Text("。", ". "))
}

// Never pass through the response, headers, or transport error text. Some
// providers echo parts of the supplied credential in authentication errors.
func responseFailure(endpoint *url.URL, res *http.Response, body []byte, readErr error) (string, string) {
	code := res.StatusCode
	switch {
	case readErr != nil:
		return i18n.Text("响应不完整", "Incomplete response"), i18n.Text("读取响应失败，请重试", "Couldn’t read the response. Please retry")
	case code >= 300 && code < 400:
		return i18n.Text("重定向", "Redirect"), i18n.Text("接口要求跳转，已停止请求以保护密钥", "Stopped at a redirect to protect your key")
	case code == 429:
		return i18n.Text("请求过多", "Rate limited"), i18n.Text("查询过于频繁，请稍后重试", "Too many requests. Try again later")
	case code >= 500:
		return i18n.Text("服务异常", "Service unavailable"), i18n.Text("服务商或网关暂时不可用，请稍后重试", "Provider or gateway unavailable. Try again later")
	case strings.Contains(res.Header.Get("Content-Type"), "text/html") || bytes.HasPrefix(bytes.TrimSpace(body), []byte("<")):
		return i18n.Text("返回网页", "HTML response"), i18n.Text("接口返回了网页，请检查网络或访问限制", "Received a web page. Check your network and access restrictions")
	case code == 401:
		return i18n.Text("身份验证失败", "Authentication failed"), i18n.Text("请确认密钥来自该服务商，且仍然有效", "Make sure this key is valid for the provider")
	case code == 403:
		if strings.HasPrefix(endpoint.Path, "/console/") {
			return i18n.Text("拒绝访问", "Access denied"), i18n.Text("请检查工作区角色与密钥的 billing:read 权限", "Check your workspace role and billing:read permission")
		}
		if endpoint.Host == "opencode.ai" {
			return i18n.Text("拒绝访问", "Access denied"), i18n.Text("请检查密钥所属工作区和 Go 订阅状态", "Check the key’s workspace and Go subscription")
		}
		return i18n.Text("拒绝访问", "Access denied"), i18n.Text("请检查 DeepSeek 账户权限与访问限制", "Check your DeepSeek permissions and access restrictions")
	case code == 404:
		return i18n.Text("接口不存在", "Endpoint not found"), i18n.Text("未找到查询接口，请检查服务商接口是否变更", "Check whether the provider’s endpoint changed")
	case code == 200:
		if !json.Valid(body) {
			return i18n.Text("非 JSON 响应", "Invalid JSON"), i18n.Text("接口未返回有效 JSON", "The service did not return valid JSON")
		}
		return i18n.Text("缺少额度字段", "Missing quota fields"), i18n.Text("未找到可用的额度字段，请检查订阅或账户状态", "No usable quota fields. Check your subscription or account")
	default:
		return i18n.Text("查询失败", "Request failed"), i18n.Text("服务商未能完成查询", "The provider could not complete this request")
	}
}

const (
	fiveHours = 5 * 3600
	week      = 7 * 24 * 3600
)

// Go may supply only the monthly reset. Estimate the previous billing date
// in UTC, clamping dates such as March 31 to the last day of February.
func monthlyWindow(reset int64) int64 {
	if reset <= 0 {
		return 0
	}
	end := time.Unix(reset, 0).UTC()
	last := time.Date(end.Year(), end.Month(), 0, end.Hour(), end.Minute(), end.Second(), 0, time.UTC)
	start := last.AddDate(0, 0, min(end.Day(), last.Day())-last.Day())
	return reset - start.Unix()
}

func (r *Reading) remaining(label string, used float64, reset, windowSeconds int64) {
	r.Metrics = append(r.Metrics, Metric{label, max(0, min(100, 100-used)), "%", reset, windowSeconds})
}
func (r *Reading) parseAPI(provider string, o object) {
	switch provider {
	case "deepseek":
		items, _ := o["balance_infos"].([]any)
		for _, item := range items {
			row, _ := item.(map[string]any)
			unit, _ := row["currency"].(string)
			if n, ok := number(row["total_balance"]); ok && (unit == "CNY" || unit == "USD") {
				r.Metrics = append(r.Metrics, Metric{i18n.Text("账户余额", "Balance"), n, unit, 0, 0})
			}
		}
	case "zen":
		if n, ok := number(o["balanceMicroCents"]); ok {
			r.Metrics = append(r.Metrics, Metric{i18n.Text("账户余额", "Balance"), n / 1e8, "USD", 0, 0})
		}
	case "go":
		access := o.obj("access")
		for i, k := range []string{"fiveHour", "week", "month"} {
			m := access.obj("meters").obj(k)
			legacy := []string{"rolling", "weekly", "monthly"}[i]
			if m == nil {
				m = o.obj("usage").obj(legacy)
			}
			if m == nil {
				m = o.obj(legacy + "Usage")
			}
			pct, ok := number(m["percent"])
			if !ok {
				pct, ok = number(m["usagePercent"])
			}
			if !ok {
				pct, ok = number(m["usedPercent"])
			}
			if !ok {
				used, u := number(m["usedMicroCents"])
				limit, l := number(m["limitMicroCents"])
				if !u || !l || limit <= 0 {
					continue
				}
				pct = used / limit * 100
			}
			reset := timestamp(m["resetsAt"])
			if reset == 0 && i == 2 {
				reset = timestamp(access["endsAt"])
			}
			if reset == 0 {
				if sec, ok := number(m["resetInSec"]); ok {
					reset = time.Now().Unix() + int64(sec)
				}
			}
			window := []int64{fiveHours, week, 0}[i]
			if i == 2 {
				window = monthlyWindow(reset)
			}
			r.remaining([]string{i18n.Text("5 小时", "5h"), i18n.Text("每周", "Weekly"), i18n.Text("每月", "Monthly")}[i], pct, reset, window)
		}
	}
}
