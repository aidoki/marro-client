package quota

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestQuotaUnitsAndWindows(t *testing.T) {
	for _, tc := range []struct {
		provider, raw string
		want          Metric
	}{
		{"zen", `{"balanceMicroCents":"4250000000","availableMicroCents":"9000000000"}`, Metric{"账户余额", 42.5, "USD", 0, 0}},
		{"deepseek", `{"balance_infos":[{"currency":"CNY","total_balance":"0.00"}]}`, Metric{"账户余额", 0, "CNY", 0, 0}},
		{"go", `{"access":{"meters":{"fiveHour":{"usedMicroCents":"2400","limitMicroCents":3000,"resetsAt":1798325837000}}}}`, Metric{"5 小时", 20, "%", 1798325837, 18000}},
		{"go", `{"usage":{"weekly":{"usagePercent":0.5}}}`, Metric{"每周", 99.5, "%", 0, 604800}},
		{"codex", `{"rateLimitsByLimitId":{"codex":{"primary":{"windowDurationMins":300,"usedPercent":90,"resetsAt":123}}}}`, Metric{"5 小时", 10, "%", 123, 18000}},
	} {
		r := Reading{}
		if tc.provider == "codex" {
			r.parseCodex(decode([]byte(tc.raw)))
		} else {
			r.parseAPI(tc.provider, decode([]byte(tc.raw)))
		}
		if len(r.Metrics) != 1 || r.Metrics[0] != tc.want {
			t.Errorf("%s: %+v", tc.provider, r)
		}
	}
	for _, provider := range []string{"go", "zen", "deepseek"} {
		r := Reading{}
		r.parseAPI(provider, decode([]byte(`{"access":{"meters":{"week":{"limitMicroCents":0}}},"balance_infos":[{}]}`)))
		if len(r.Metrics) != 0 {
			t.Error("fabricated balance")
		}
	}
}

func TestCredentialSources(t *testing.T) {
	home := t.TempDir()
	for _, k := range []string{"OPENCODE_CONFIG", "OPENCODE_READ_KEY", "OPENCODE_API_KEY", "OPENCODE_GO_API_KEY", "OPENCODE_ZEN_API_KEY", "DEEPSEEK_API_KEY", "XDG_CONFIG_HOME", "XDG_DATA_HOME"} {
		t.Setenv(k, "")
	}
	t.Setenv("HOME", home)
	t.Setenv("PROVIDER_TEST", "cfg")
	path := filepath.Join(home, "cfg.jsonc")
	t.Setenv("OPENCODE_CONFIG", path)
	if e := os.WriteFile(path, []byte(`{ // global
 "provider":{"opencode-go":{"options":{"apiKey":"{env:PROVIDER_TEST}"}},"deepseek":{"options":{"baseURL":"https://gateway.example","apiKey":"gateway"}},},}`), 0600); e != nil {
		t.Fatal(e)
	}
	if k, _ := credential("go", ""); k != "cfg" {
		t.Error("config")
	}
	for _, p := range []string{"zen", "deepseek"} {
		if k, _ := credential(p, ""); k != "" {
			t.Error("cross-account credential")
		}
	}
	t.Setenv("OPENCODE_GO_API_KEY", "env")
	if k, _ := credential("go", ""); k != "env" {
		t.Error("environment")
	}
	if k, _ := credential("go", "local"); k != "local" {
		t.Error("keychain")
	}
}

func TestClaudeObservationUsesStatusTime(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "claude"), []byte("#!/bin/sh\necho '{\"loggedIn\":true}'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	now := time.Now()
	var current limits
	used := 100.0
	current.Five = &window{Used: &used, Reset: now.Add(time.Hour).Unix()}
	data, err := json.Marshal(current)
	if err != nil {
		t.Fatal(err)
	}
	if err := Relay(strings.NewReader(`{"rate_limits":`+string(data)+`}`), io.Discard, dir); err != nil {
		t.Fatal(err)
	}
	observation := now.Add(-15 * time.Minute)
	if err := os.Chtimes(filepath.Join(dir, "cache", "claude-rate-limits.json"), observation, observation); err != nil {
		t.Fatal(err)
	}
	got := Read("claude", "", dir)
	if got.ObservedAt != observation.Unix() || len(got.Metrics) != 1 || got.Metrics[0].Value != 0 {
		t.Fatal(got)
	}
}

func TestStatusRelay(t *testing.T) {
	dir := t.TempDir()
	payload := `{"private":"abc","rate_limits":{"five_hour":{"used_percentage":5,"resets_at":1999999999,"private":"abc"}}}`
	var out bytes.Buffer
	if e := Relay(strings.NewReader(payload), &out, dir); e != nil || payload != out.String() {
		t.Fatal("passthrough")
	}
	data, e := os.ReadFile(filepath.Join(dir, "cache", "claude-rate-limits.json"))
	var l limits
	if e != nil || bytes.Contains(data, []byte("private")) || json.Unmarshal(data, &l) != nil || l.Five == nil || *l.Five.Used != 5 {
		t.Fatal("unexpected cache")
	}
}

type fakeTransport func(*http.Request) (*http.Response, error)

func (f fakeTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestProviderDiagnostics(t *testing.T) {
	old := client
	defer func() { client = old }()
	for _, tc := range []struct {
		provider    string
		status      int
		body        string
		want, avoid string
	}{
		{"go", 401, `{"error":{"message":"Unauthorized secret-value"}}`, "401", "billing:read"},
		{"zen", 403, `{"message":"forbidden secret-value"}`, "billing:read", "401"},
		{"deepseek", 401, `{"error":{"type":"authentication_error","message":"secret-value"}}`, "401", "billing:read"},
		{"deepseek", 403, `<html>blocked secret-value</html>`, "网页", "密钥无效"},
		{"deepseek", 429, `{}`, "429", "401"},
		{"zen", 200, `<html>secret-value</html>`, "网页", "billing:read"},
		{"go", 200, `{"usage":{}}`, "额度字段", "401"},
	} {
		client = &http.Client{Transport: fakeTransport(func(req *http.Request) (*http.Response, error) {
			if req.Header.Get("Authorization") != "Bearer secret-value" {
				t.Fatal("authorization header missing")
			}
			return &http.Response{StatusCode: tc.status, Body: io.NopCloser(strings.NewReader(tc.body)), Header: http.Header{}}, nil
		})}
		r := Read(tc.provider, "secret-value", "")
		raw, _ := json.Marshal(r)
		s := string(raw)
		if r.Error == "" || !strings.Contains(s, tc.want) || strings.Contains(s, tc.avoid) || strings.Contains(s, "secret-value") || !strings.Contains(s, "HTTP ") {
			t.Errorf("%s %d incorrect diagnosis", tc.provider, tc.status)
		}
		if tc.provider == "go" && (!strings.Contains(s, "/console/api/go/status") || !strings.Contains(s, "/inference/go/v1/usage") || !strings.Contains(s, "/zen/go/v1/usage")) {
			t.Error("lost endpoint details")
		}
	}
	client = &http.Client{Transport: fakeTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path == "/console/api/go/status" {
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"access":{"meters":{"week":{"usedMicroCents":"20","limitMicroCents":"20"}}}}`))}, nil
		}
		return &http.Response{StatusCode: 401, Body: io.NopCloser(strings.NewReader("{}"))}, nil
	})}
	ok := Read("go", "secret-value", "")
	raw, _ := json.Marshal(ok)
	if ok.Error != "" || len(ok.Metrics) != 1 || ok.Metrics[0].Value != 0 || strings.Contains(string(raw), "401") {
		t.Fatal("successful fallback must clear initial failure and keep zero")
	}
}

func TestOpenCodeGoUsagePercent(t *testing.T) {
	const usage = `{"usage":{
  "rolling":{"status":"ok","percent":0,"resetsAt":"2026-12-23T05:18:46.000Z"},
  "weekly":{"status":"ok","percent":0,"resetsAt":"2026-12-28T00:00:00.000Z"},
  "monthly":{"status":"ok","percent":10,"resetsAt":"2026-12-30T05:52:22.000Z"}
 }}`
	old := client
	defer func() { client = old }()
	var paths []string
	client = &http.Client{Transport: fakeTransport(func(req *http.Request) (*http.Response, error) {
		paths = append(paths, req.URL.Path)
		if req.URL.Path != "/inference/go/v1/usage" {
			return &http.Response{StatusCode: 403, Body: io.NopCloser(strings.NewReader("{}"))}, nil
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(usage))}, nil
	})}
	got := Read("go", "test-key", "")
	want := []Metric{
		{"5 小时", 100, "%", time.Date(2026, 12, 23, 5, 18, 46, 0, time.UTC).Unix(), 18000},
		{"每周", 100, "%", time.Date(2026, 12, 28, 0, 0, 0, 0, time.UTC).Unix(), 604800},
		{"每月", 90, "%", time.Date(2026, 12, 30, 5, 52, 22, 0, time.UTC).Unix(), 30 * 86400},
	}
	if got.Error != "" || len(got.Diagnostics) != 0 || !slices.Equal(got.Metrics, want) || len(paths) != 1 {
		t.Fatalf("requests %v, reading %+v, want only the usage endpoint and %+v", paths, got, want)
	}
}

func TestMonthlyWindow(t *testing.T) {
	for _, tc := range []struct {
		date string
		days int64
	}{
		{"2026-03-15", 28}, {"2024-03-15", 29}, {"2026-03-31", 31}, {"2027-01-01", 31},
	} {
		reset, err := time.Parse(time.DateOnly, tc.date)
		if err != nil {
			t.Fatal(err)
		}
		if got := monthlyWindow(reset.Unix()); got != tc.days*86400 {
			t.Errorf("%s: got %d seconds", tc.date, got)
		}
	}
}
