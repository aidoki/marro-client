package briefing

import (
	"encoding/json"
	"strings"
	"testing"

	"marro/core/internal/index"
)

func TestWorkDisplayRestoresProjectAndCommitSubjects(t *testing.T) {
	g, _ := scheduledGenerator(t)
	start := at(21, 10, 0).UnixMilli()
	seedReview(t, g, "change", "", start, request("分批提交"), index.RecordRow{Role: "assistant", Kind: "tool_call", ToolName: "Edit", FilePath: "/repo/app/a.go"}, result("[main abc1234] add heatmap"), result("[main bcd2345] add heatmap"), result("[main fed4321] add menu picker"))
	tasks := []index.TaskRow{{HostID: "local", RepoRoot: "/repo/app"}}
	for _, id := range []string{"change-2", "change-3", "change-4"} {
		refs, _ := json.Marshal([]proof{{Record: id, Session: "change", Host: "local", Status: "committed"}})
		tasks = append(tasks, index.TaskRow{HostID: "local", Status: "committed", EvidenceJSON: string(refs)})
	}
	data, _ := json.Marshal(tasks)
	for _, kind := range []string{"daily", "weekly"} {
		row := index.BriefingRow{Kind: kind, BodySource: "partial", WindowStart: start, WindowEnd: start + 10000, EvidenceJSON: string(data), Markdown: "**未归属项目 · P1**\n- 分批提交。 [2]\n- 分批提交。 [3]\n- 分批提交。 [4]"}
		g.RestoreSubjects(t.Context(), &row)
		if !strings.Contains(row.Markdown, "**app**") || !strings.Contains(row.Markdown, "add heatmap [2] [3]") || !strings.Contains(row.Markdown, "add menu picker [4]") || strings.Contains(row.Markdown, "/repo") {
			t.Fatal(row.Markdown)
		}
		var got []index.TaskRow
		if json.Unmarshal([]byte(row.EvidenceJSON), &got) != nil || got[1].RepoRoot != "/repo/app" {
			t.Fatal("missing filter project")
		}
	}
}
