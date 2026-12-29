package timeline

import (
	"context"
	"fmt"
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"marro/core/internal/i18n"
	"marro/core/internal/index"
	"marro/core/internal/outcome"
)

// A step owns a slice of one activity. Only compact facts leave the index.
type ReviewStep struct {
	Activity, Session, Host, Agent, Project string
	Start, End, Tokens                      int64
	Intent, Test, Outcome                   string
	Seq, Tools, Commits                     int
	Files, Operations, CommitMessages       []string
	Failed                                  bool
	Root, Task                              string `json:"-"`
	routine, cancelled, answered, internal  bool
}

var (
	check          = regexp.MustCompile(`(?i)^(health[ -]?check\b|heartbeat\b|ping\b|pong\b|gpu 空闲.*巡检|.{1,24}gpu 空闲.*巡检 run \d+|例行巡检|定时巡检|测试连接|连接测试|环境初始化|初始化环境|心跳检测)`)
	greeting       = regexp.MustCompile(`(?i)^(hello|hi|hey|test|你好|在吗|测试|试一下|测试一下|ok|好的|收到|继续|确认|谢谢|thanks|home|kfc)[ !！?？。.，,~]*$`)
	attachment     = regexp.MustCompile(`(?i)^(?:</image>|<<<\s*|<image\b[^>]*>(?:</image>)?|\[image #?\d+\]|\[\d{2,4}[-:]\d[^\]\n]{0,66}\])\s*`)
	wrapper        = regexp.MustCompile(`(?i)^(\[orca[: ]|\[T\+\d+|<guardian_context_omission>|<t3_code_instructions>|<runtime_info>|you are working inside orca,|# agents\.md instructions|<bot_profile>|<environment_context>|<system.reminder>|<instructions>|<turn_aborted>|<send_user_message_question_reply>|<user_instructions>|time sampled while preparing|this session is being continued|\(untitled )`)
	secret         = regexp.MustCompile(`(?i)(https?://\S+|(?:api[_-]?key|password|token|secret|authorization)\s*[:=]\s*\S+|bearer\s+\S+|[a-z0-9_-]{32,}|(?:~?/[^\s/]+){2,}|[\w.+-]+@[\w.-]+\.[a-z]{2,})`)
	commitLine     = regexp.MustCompile(`(?m)^\[[^\]\n]+ [a-f0-9]{7,40}\] (.+)`)
	t3UserRequest  = regexp.MustCompile(`(?is)<user_request>\s*(.*?)\s*</user_request>`)
	t3Instructions = regexp.MustCompile(`(?is)<t3_code_instructions>.*?</t3_code_instructions>`)
	t3RuntimeInfo  = regexp.MustCompile(`(?is)<runtime_info>.*?</runtime_info>`)
	attachedImage  = regexp.MustCompile(`(?im)^\s*\[Attached image [^\n]*\]\s*$`)
)

var operation = map[string]string{"rg": i18n.Text("搜索代码", "Search code"), "grep": i18n.Text("搜索代码", "Search code"), "find": i18n.Text("查找文件", "Find files"), "git": i18n.Text("检查版本记录", "Check version history"), "cat": i18n.Text("查看文件", "Read files"), "sed": i18n.Text("查看文件", "Read files"), "read": i18n.Text("查看文件", "Read files"), "read_file": i18n.Text("查看文件", "Read files"), "glob": i18n.Text("查找文件", "Find files"), "web_search": i18n.Text("查阅资料", "Look up references"), "web_fetch": i18n.Text("查阅资料", "Look up references"), "pytest": i18n.Text("运行测试", "Run tests"), "xcodebuild": i18n.Text("构建项目", "Build project")}

func unwrapPrompt(s string) string {
	s = strings.TrimSpace(s)
	// Unwrap nested <USER_REQUEST> / <user_request> envelopes (e.g. Antigravity + T3 Code).
	for range 2 {
		if m := t3UserRequest.FindStringSubmatch(s); len(m) == 2 {
			if inner := strings.TrimSpace(m[1]); inner != "" {
				s = inner
				continue
			}
		}
		break
	}
	s = t3Instructions.ReplaceAllString(s, "")
	s = t3RuntimeInfo.ReplaceAllString(s, "")
	s = strings.TrimSpace(s)
	if stripped := strings.TrimSpace(attachedImage.ReplaceAllString(s, "")); stripped != "" {
		s = stripped
	}
	return s
}

func ReviewLabel(s string) string {
	s = unwrapPrompt(s)
	for strings.HasPrefix(strings.ToLower(s), "[orca:") {
		_, rest, ok := strings.Cut(s, "]\n")
		if !ok {
			return ""
		}
		s = strings.TrimSpace(rest)
	}
	for attachment.MatchString(s) {
		s = attachment.ReplaceAllString(s, "")
	}
	if wrapper.MatchString(s) || strings.HasPrefix(s, "<image") || strings.HasPrefix(s, ">>>") || strings.HasPrefix(strings.ToLower(s), "[your ") {
		return ""
	}
	if i := strings.Index(strings.ToLower(s), "last reply:"); i >= 0 {
		s = s[:i]
	}
	return firstLineTrim(secret.ReplaceAllString(s, "…"), 100)
}

func assistantOutcome(s string) string {
	inCode := false
	for _, raw := range strings.Split(s, "\n") {
		line := strings.TrimSpace(raw)
		if strings.HasPrefix(line, "```") {
			inCode = !inCode
			continue
		}
		if inCode || line == "" || strings.HasPrefix(line, "[tool:") || strings.HasPrefix(line, "|") || strings.HasPrefix(line, "---") {
			continue
		}
		line = strings.TrimLeft(line, "#>-*• ")
		line = strings.ReplaceAll(line, "**", "")
		line = strings.ReplaceAll(line, "`", "")
		line = strings.TrimSpace(line)
		if len([]rune(line)) < 6 {
			continue
		}
		cleaned := ReviewLabel(line)
		if cleaned == "" || greeting.MatchString(cleaned) {
			continue
		}
		return firstLineTrim(cleaned, 90)
	}
	return ""
}

func (s *ReviewStep) finish() bool {
	if !s.answered && s.Tools == 0 && s.Tokens == 0 && s.Commits == 0 && len(s.Files) == 0 && s.Test == "" && !s.Failed && s.End == s.Start {
		s.routine = true
	}
	if s.routine && len(s.Files)+s.Commits > 0 {
		s.Intent = i18n.Text("处理文件变更", "Update files")
	}
	if s.routine && s.Failed {
		s.Intent = i18n.Text("例行检查异常", "Routine check failed")
	}
	if s.Intent == "" {
		s.Intent = i18n.Text("继续处理项目任务", "Continue project work")
	}
	if s.routine && len(s.Files)+s.Commits == 0 && !s.Failed {
		return false
	}
	if s.cancelled && len(s.Files)+s.Commits == 0 && s.Test == "" && !s.Failed {
		return false
	}
	return true
}

// ReviewSteps clips turns to the requested window, even when their parent task spans days.
// Use the existing activity boundaries, but never inherit a whole task's title or test result.
func (e *Engine) ReviewSteps(ctx context.Context, from, to int64, filter index.SessionFilter) (work, folded []ReviewStep, err error) {
	q := `SELECT a.activity_id,s.session_id,s.host_id,s.agent,COALESCE(NULLIF(s.repo_root,''),s.cwd,''),COALESCE(t.task_id,''),
 substr(s.title,1,200),r.seq,r.kind,r.role,COALESCE(r.tool_name,''),COALESCE(o.command,''),r.is_error,COALESCE(r.file_path,''),COALESCE(r.ts,a.started_at),
 CASE
   WHEN r.role='user' AND instr(r.content,'<user_request>')>0 THEN substr(r.content,instr(r.content,'<user_request>'),4096)
   WHEN r.role='user' THEN substr(r.content,1,4096)
   WHEN r.kind='message' AND r.role='assistant' THEN substr(r.content,1,1024)
   WHEN r.kind IN ('tool_result','error') THEN substr(r.content,1,4096)
   ELSE ''
 END
 FROM activities a JOIN sessions s ON s.session_id=a.session_id
 LEFT JOIN task_activities t ON t.activity_id=a.activity_id
 JOIN record_projection r ON r.session_id=a.session_id AND r.seq BETWEEN a.start_seq AND a.end_seq
 LEFT JOIN record_overview o ON o.record_id=CASE WHEN r.kind='tool_call' THEN r.overview_key END
 WHERE a.updated_at>=? AND a.started_at<=? AND COALESCE(r.ts,a.started_at) BETWEEN ? AND ?
 AND r.kind IN ('message','tool_call','tool_result','error','boundary')`
	args := []any{from, to, from, to}
	if hidden, a := filter.HiddenSQL(); hidden != "" {
		q += " AND a.session_id NOT IN (" + hidden + ")"
		args = append(args, a...)
	}
	rows, err := e.store.DB().QueryContext(ctx, q+" ORDER BY a.activity_id,r.seq,r.rowid_id", args...)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	var turns []*ReviewStep
	var cur *ReviewStep
	var skipSession string
	for rows.Next() {
		var meta ReviewStep
		var title, kind, role, tool, command, file, content string
		var ts int64
		var bad bool
		if err = rows.Scan(&meta.Activity, &meta.Session, &meta.Host, &meta.Agent, &meta.Root, &meta.Task, &title, &meta.Seq, &kind, &role, &tool, &command, &bad, &file, &ts, &content); err != nil {
			return nil, nil, err
		}
		if meta.Session == skipSession || internalPrompt(title) {
			continue
		}
		user := kind == "message" && role == "user"
		if user && internalPrompt(content) {
			skipSession = meta.Session
			if cur != nil && cur.Session == meta.Session {
				cur.internal = true
			}
			continue
		}
		label := ""
		if user {
			label = ReviewLabel(content)
		}
		start := cur == nil || cur.Activity != meta.Activity || !sameDay(ts, cur.Start)
		if !start && label != "" && cur.Intent != "" && (!greeting.MatchString(label) || cur.routine) {
			start = true
		}
		if start {
			meta.Project = path.Base(meta.Root)
			if meta.Root == "" || meta.Root == "/" {
				meta.Project = i18n.Text("未归属项目", "No project")
			}
			meta.Start = ts
			cur = &meta
			turns = append(turns, cur)
		}
		cur.End = max(cur.End, ts)
		cur.Start = min(cur.Start, ts)
		if label != "" && cur.Intent == "" {
			cur.Intent = label
			cur.routine = check.MatchString(label) || greeting.MatchString(label)
			if check.MatchString(label) {
				cur.Intent = i18n.Text("例行检查", "Routine check")
			} else if cur.routine {
				cur.Intent = i18n.Text("简短交流", "Brief exchange")
			}
		}
		if cur.Intent == "" && !user && kind != "boundary" && (kind != "message" || role == "assistant") {
			cur.Intent = ReviewLabel(title)
			cur.routine = cur.Intent == "" || check.MatchString(cur.Intent) || greeting.MatchString(cur.Intent)
			if cur.routine {
				cur.Intent = i18n.Text("例行活动", "Routine activity")
			}
		}
		if user && strings.HasPrefix(strings.TrimSpace(content), "<turn_aborted>") {
			cur.cancelled = true
		}
		if kind == "message" && role == "assistant" {
			cur.answered = true
			if note := assistantOutcome(content); note != "" {
				cur.Outcome = note
			}
		}
		if kind == "tool_call" {
			cur.Tools++

			for _, name := range []string{command, strings.ToLower(tool)} {
				if op := operation[name]; op != "" && !slices.Contains(cur.Operations, op) {
					cur.Operations = append(cur.Operations, op)
				}
			}
			switch strings.ToLower(tool) {
			case "edit", "write", "write_file", "write_to_file", "edit_file", "apply_patch", "multiedit", "str_replace_editor", "replace_file_content", "multi_replace_file_content":
				name := path.Base(file)
				if file == "" {
					name = i18n.Text("文件编辑", "File edit")
				}
				if !slices.Contains(cur.Files, name) {
					cur.Files = append(cur.Files, name)
				}
				if cur.Test == "passed" {
					cur.Test = ""
				}
			}
		}
		if kind == "error" || kind == "tool_result" {
			low := strings.ToLower(content)
			if strings.Contains(low, "user cancel") || strings.Contains(low, "user aborted") {
				cur.cancelled = true
				continue
			}
			if m := commitLine.FindStringSubmatch(content); len(m) == 2 {
				cur.Commits++
				if msg := ReviewLabel(m[1]); msg != "" && len(cur.CommitMessages) < 2 && !slices.Contains(cur.CommitMessages, msg) {
					cur.CommitMessages = append(cur.CommitMessages, msg)
				}
			}
			if test := outcome.ClassifyTestOutput(kind, false, content); test != "" && kind != "error" {
				cur.Test = test
				cur.Failed = test == "failed"
			} else if bad || kind == "error" || outcome.IsCommandErrorText(content) {
				cur.Failed = true
			}
		}
	}
	if err = rows.Err(); err != nil {
		return nil, nil, err
	}
	if len(turns) == 0 {
		return
	}
	bySession := map[string][]*ReviewStep{}
	sort.SliceStable(turns, func(i, j int) bool { return turns[i].Start < turns[j].Start })
	for _, s := range turns {
		bySession[s.Session] = append(bySession[s.Session], s)
	}
	usage, err := e.store.DB().QueryContext(ctx, `SELECT session_id,ts,COALESCE(`+index.EventTokensSQL+`,0) FROM usage_events WHERE ts BETWEEN ? AND ?`, from, to)
	if err != nil {
		return nil, nil, err
	}
	defer usage.Close()
	for usage.Next() {
		var session string
		var ts, n int64
		if err = usage.Scan(&session, &ts, &n); err != nil {
			return nil, nil, err
		}
		turns := bySession[session]
		i := sort.Search(len(turns), func(i int) bool { return turns[i].Start > ts }) - 1
		if i >= 0 && ts <= turns[i].End {
			turns[i].Tokens += n
		}
	}
	if err = usage.Err(); err != nil {
		return nil, nil, err
	}
	seen := map[[3]string]bool{}
	for _, s := range turns {
		key := [3]string{s.Root, s.Intent, time.UnixMilli(s.Start).Format("2006-01-02")}
		if s.Intent != "" && !s.routine && !s.Failed && len(s.Files)+s.Commits == 0 && s.Test == "" {
			if seen[key] && (s.Tools == 0 || !s.answered) {
				s.routine = true
			}
			seen[key] = true
		}
		if s.internal {
			continue
		}
		if s.Intent == "" && len(s.Files)+s.Commits == 0 && !s.Failed && s.Test == "" {
			s.Intent = i18n.Text("环境与上下文初始化", "Set up environment and context")
			s.routine = true
		}
		if s.finish() {
			work = append(work, *s)
		} else {
			folded = append(folded, *s)
		}
	}
	return
}

func internalPrompt(s string) bool {
	s = strings.TrimSpace(s)
	return strings.HasPrefix(s, "Marro timeline review.") || strings.HasPrefix(s, "Marro work brief.") || strings.HasPrefix(s, "Marro 工作阶段归纳任务") || strings.HasPrefix(s, "Marro 工作简报任务。") || strings.HasPrefix(s, "写一份给本人阅读的中文")
}

func sameDay(a, b int64) bool {
	x, y := time.UnixMilli(a), time.UnixMilli(b)
	return x.Year() == y.Year() && x.YearDay() == y.YearDay()
}

func (s ReviewStep) Facts() string {
	var facts []string
	genericEdit := i18n.Text("文件编辑", "File edit")
	var namedFiles []string
	for _, f := range s.Files {
		if f != "" && f != genericEdit {
			namedFiles = append(namedFiles, f)
		}
	}
	if n := len(namedFiles); n > 0 {
		shown := namedFiles[:min(3, n)]
		list := strings.Join(shown, i18n.Text("、", ", "))
		if n > 3 {
			facts = append(facts, fmt.Sprintf(i18n.Text("修改 %s 等 %d 个文件", "Edited %s (+%d more)"), list, n-3))
		} else {
			facts = append(facts, fmt.Sprintf(i18n.Text("修改 %s", "Edited %s"), list))
		}
	} else if n := len(s.Files); n > 0 {
		facts = append(facts, fmt.Sprintf(i18n.Text("%d 项文件编辑", "File edits: %d"), n))
	}
	if len(s.CommitMessages) > 0 {
		facts = append(facts, i18n.Text("提交：", "Commit: ")+strings.Join(s.CommitMessages, i18n.Text("；", "; ")))
	} else if s.Commits > 0 {
		facts = append(facts, fmt.Sprintf(i18n.Text("%d 次提交", "Commits: %d"), s.Commits))
	}
	if s.Test == "passed" {
		facts = append(facts, i18n.Text("测试通过", "Tests passed"))
	} else if s.Test == "failed" {
		facts = append(facts, i18n.Text("测试失败", "Tests failed"))
	}
	if s.Failed && s.Test != "failed" {
		facts = append(facts, i18n.Text("操作出现异常", "Action failed"))
	}
	if s.Outcome != "" && !strings.EqualFold(s.Outcome, s.Intent) {
		facts = append(facts, s.Outcome)
	}
	if len(facts) == 0 {
		facts = slices.Clone(s.Operations)
		if len(facts) == 0 && s.Tools > 0 {
			facts = append(facts, fmt.Sprintf(i18n.Text("调用工具 %d 次", "Tool calls: %d"), s.Tools))
		}
	}
	return strings.Join(facts, i18n.Text("，", ", "))
}
