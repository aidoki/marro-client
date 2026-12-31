package quota

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"time"

	"marro/core/internal/i18n"
)

func command(ctx context.Context, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = os.TempDir()
	cmd.WaitDelay = time.Second
	return cmd
}

func (r *Reading) codex() {
	r.Source = "Codex CLI"
	ctx, cancel := context.WithTimeout(context.Background(), 16*time.Second)
	defer cancel()
	cmd := command(ctx, "codex", "app-server")
	in, _ := cmd.StdinPipe()
	out, _ := cmd.StdoutPipe()
	if cmd.Start() != nil {
		r.Error = i18n.Text("未找到可用的 Codex CLI", "Codex CLI not found")
		return
	}
	defer func() { in.Close(); cancel(); cmd.Wait() }()
	r.Error = i18n.Text("请检查 Codex CLI 登录和网络", "Check Codex CLI sign-in and network")
	io.WriteString(in, "{\"id\":1,\"method\":\"initialize\",\"params\":{\"clientInfo\":{\"name\":\"marro\",\"title\":\"Marro\",\"version\":\"1.0\"}}}\n")
	lines := bufio.NewScanner(out)
	lines.Buffer(nil, 2<<20)
	for lines.Scan() {
		reply := decode(lines.Bytes())
		switch reply["id"] {
		case json.Number("1"):
			io.WriteString(in, "{\"method\":\"initialized\",\"params\":{}}\n{\"id\":2,\"method\":\"account/rateLimits/read\",\"params\":null}\n")
		case json.Number("2"):
			if result := reply.obj("result"); result != nil {
				r.Error = ""
				r.parseCodex(result)
			}
			return
		}
	}
}
func (r *Reading) parseCodex(result object) {
	limits := result.obj("rateLimitsByLimitId").obj("codex")
	if limits == nil {
		limits = result.obj("rateLimits")
	}
	if plan, ok := limits["planType"].(string); ok {
		r.Source += " · " + plan
	}
	for i, k := range []string{"primary", "secondary"} {
		w := limits.obj(k)
		used, ok := number(w["usedPercent"])
		if !ok {
			continue
		}
		label := []string{i18n.Text("主额度", "Primary"), i18n.Text("次额度", "Secondary")}[i]
		mins, _ := number(w["windowDurationMins"])
		if mins > 0 {
			switch {
			case mins == 10080:
				label = i18n.Text("每周", "Weekly")
			case int(mins)%60 == 0:
				label = strconv.Itoa(int(mins)/60) + i18n.Text(" 小时", "h")
			default:
				label = strconv.Itoa(int(mins)) + i18n.Text(" 分钟", "min")
			}
		}
		r.remaining(label, used, timestamp(w["resetsAt"]), int64(mins*60))
	}
	credits := limits.obj("credits")
	if bal, ok := number(credits["balance"]); ok && credits["unlimited"] != true {
		r.Metrics = append(r.Metrics, Metric{i18n.Text("额外积分", "Extra credits"), bal, i18n.Text("积分", "credits"), 0, 0})
	}
}
func (r *Reading) agy() {
	r.Source = "Antigravity CLI"
	ctx, cancel := context.WithTimeout(context.Background(), 18*time.Second)
	defer cancel()
	raw, e := command(ctx, "agy", "usage", "--json").Output()
	if e != nil {
		r.Error = i18n.Text("请检查 agy 登录和网络", "Check agy sign-in and network")
		return
	}
	groups, _ := decode(raw).obj("command").obj("data")["groups"].([]any)
	for _, g := range groups {
		group, _ := g.(map[string]any)
		name, _ := group["name"].(string)
		buckets, _ := group["buckets"].([]any)
		for _, kind := range []string{"5h", "weekly", "other"} {
			for _, b := range buckets {
				bucket, _ := b.(map[string]any)
				f, ok := number(bucket["remaining_fraction"])
				if !ok {
					continue
				}
				window, _ := bucket["window"].(string)
				label, known := map[string]string{"weekly": i18n.Text("每周", "Weekly"), "5h": i18n.Text("5 小时", "5h")}[window]
				if !known {
					window = "other"
					label, _ = bucket["name"].(string)
				}
				if kind == window {
					r.remaining(name+" · "+label, (1-f)*100, timestamp(bucket["reset_time"]), map[string]int64{"5h": fiveHours, "weekly": week}[window])
				}
			}
		}
	}
}

// Claude Code supplies usage in statusLine input. Pass the full input through
// to the existing renderer, retaining only the two numeric usage windows.
type window struct {
	Used  *float64 `json:"used_percentage"`
	Reset int64    `json:"resets_at"`
}
type limits struct {
	Five *window `json:"five_hour"`
	Week *window `json:"seven_day"`
}

func Relay(in io.Reader, out io.Writer, dir string) error {
	var buf bytes.Buffer
	if _, err := io.Copy(out, io.TeeReader(in, &buf)); err != nil {
		return err
	}
	var payload struct {
		Limits *limits `json:"rate_limits"`
	}
	if json.Unmarshal(buf.Bytes(), &payload) != nil {
		return nil
	}
	path := filepath.Join(dir, "cache", "claude-rate-limits.json")
	if payload.Limits == nil {
		os.Remove(path)
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), "claude-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(payload.Limits)
	if closeErr := f.Close(); closeErr != nil {
		return closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
func (r *Reading) claude(dir string) {
	r.Source = "Claude Code"
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	raw, _ := command(ctx, "claude", "auth", "status", "--json").Output()
	if decode(raw)["loggedIn"] != true {
		r.Error = i18n.Text("未登录或未安装 Claude Code", "Install Claude Code and sign in")
		return
	}
	p := filepath.Join(dir, "cache", "claude-rate-limits.json")
	info, e := os.Stat(p)
	if e != nil || time.Since(info.ModTime()) > 30*time.Minute {
		r.Error = i18n.Text("等待 Claude Code 状态栏更新", "Waiting for Claude Code status line")
		return
	}
	var data limits
	raw, _ = os.ReadFile(p)
	if json.Unmarshal(raw, &data) != nil {
		return
	}
	r.ObservedAt = info.ModTime().Unix()
	r.Source += " · " + info.ModTime().Format("15:04")
	for i, w := range []*window{data.Five, data.Week} {
		if w != nil && w.Used != nil && w.Reset > time.Now().Unix() {
			r.remaining([]string{i18n.Text("5 小时", "5h"), i18n.Text("每周", "Weekly")}[i], *w.Used, w.Reset, []int64{fiveHours, week}[i])
		}
	}
}
