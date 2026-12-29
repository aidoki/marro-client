package briefing

import (
	"encoding/json"
	"strings"

	"marro/core/internal/i18n"
	"marro/core/internal/index"
)

// ListTasks is newest first. Drop infrastructure messages before applying the
// prompt budget so periodic probes cannot crowd out interactive work.
func reportTopics(tasks []index.TaskRow) []index.TaskRow {
	type key struct{ host, repo, title string }
	seen := map[key]int{}
	out := make([]index.TaskRow, 0)
	for _, t := range tasks {
		title := strings.Join(strings.Fields(t.Title), " ")
		lower := strings.ToLower(title)
		switch {
		case strings.HasPrefix(lower, "marro work brief."), strings.HasPrefix(lower, "marro 工作简报任务。"), lower == "", lower == "home", lower == "(untitled task)", lower == "(untitled session)",
			strings.HasPrefix(lower, "[orca:"), strings.HasPrefix(lower, "[orca rules update:"),
			strings.HasPrefix(lower, "you are working inside orca,"), strings.HasPrefix(lower, "# agents.md instructions"),
			strings.HasPrefix(lower, "<bot_profile>"), strings.HasPrefix(lower, "<environment_context>"):
			continue
		case strings.HasPrefix(lower, "health check.") && strings.Contains(lower, "pong"):
			if t.Status != "blocked" {
				continue
			}
			title = i18n.Text("健康检查异常", "Health check failed")
		case strings.HasPrefix(lower, "gpu 空闲") && strings.Contains(lower, "巡检 run "):
			if t.Status != "blocked" {
				continue
			}
			title = i18n.Text("GPU 空闲巡检异常", "GPU idle check failed")
		}
		k := key{t.HostID, t.RepoRoot, strings.ToLower(title)}
		if i, ok := seen[k]; ok {
			out[i].ActivityIDs = append(out[i].ActivityIDs, t.ActivityIDs...)
			continue
		}
		seen[k] = len(out)
		t.Title = title
		// Keep navigation IDs, but leave raw evidence and agent messages in the timeline.
		t.EvidenceJSON = "{}"
		out = append(out, t)
	}
	return out
}

// Number before batching so citations always refer to the saved snapshot.
type reportTopic struct {
	Title, Status string
	Verdict       string `json:",omitempty"`
	task          index.TaskRow
}

func numberTopics(tasks []index.TaskRow) []reportTopic {
	n := 0
	topics := make([]reportTopic, 0, len(tasks))
	for _, t := range tasks {
		title := []rune(t.Title)
		topics = append(topics, reportTopic{string(title[:min(len(title), 180)]), t.Status, verdict(t, &n), t})
	}
	return topics
}

func (p Prompt) render(tasks []index.TaskRow) string {
	data, _ := json.Marshal(numberTopics(tasks))
	return p.Prefix + p.Text + p.Suffix + "\n" + string(data)
}
