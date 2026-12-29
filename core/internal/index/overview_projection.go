package index

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"path"
	"regexp"
	"strings"
)

// Never persist command arguments in the overview.
var overviewIdentifier = regexp.MustCompile("^[[:alnum:]_][[:alnum:]_.:+@ -]{0,127}$")
var firstCommand = regexp.MustCompile("^(?:[A-Za-z_][A-Za-z0-9_]*=[^[:space:];&|]+[[:blank:]]+)*(?:'([^']+)'|\"([^\"]+)\"|([^[:space:];&|<>()]+))(?:[[:space:];&|]|$)")

func safeMetricName(name string) string {
	if overviewIdentifier.MatchString(name) {
		return name
	}
	return ""
}

func programBase(file string) string {
	return safeMetricName(path.Base(strings.ReplaceAll(file, "\\", "/")))
}

func executableName(command string) string {
	m := firstCommand.FindStringSubmatch(strings.TrimSpace(command))
	if m == nil {
		return ""
	}
	return programBase(m[1] + m[2] + m[3])
}

func toolFacts(name string, input *string) (skill, program string) {
	if input == nil {
		return "", ""
	}
	var args struct {
		Name        string
		Skill       string
		Command     json.RawMessage
		CommandLine string
		Cmd         string
		Path        string
		FilePath    string `json:"file_path"`
	}
	if json.Unmarshal([]byte(*input), &args) != nil {
		return "", ""
	}
	switch strings.TrimPrefix(strings.ToLower(name), "functions.") {
	case "skill", "load_skill":
		if args.Skill != "" {
			return safeMetricName(args.Skill), ""
		}
		return safeMetricName(args.Name), ""
	case "read", "read_file":
		file := args.Path
		if file == "" {
			file = args.FilePath
		}
		file = strings.ReplaceAll(file, "\\", "/")
		if path.Base(file) == "SKILL.md" {
			return safeMetricName(path.Base(path.Dir(file))), ""
		}
	case "bash", "shell", "local_shell", "exec_command", "run_command":
		cmd := args.Cmd
		if cmd == "" {
			cmd = args.CommandLine
		}
		if len(args.Command) > 0 && json.Unmarshal(args.Command, &cmd) != nil {
			var argv []string
			if json.Unmarshal(args.Command, &argv) == nil && len(argv) > 0 {
				return "", programBase(argv[0])
			}
			return "", ""
		}
		return "", executableName(cmd)
	}
	return "", ""
}

// Codex also records skills explicitly embedded in a user context message.
func embeddedSkill(body string) string {
	body = strings.TrimSpace(body)
	if !strings.HasPrefix(body, "<skill>") || !strings.HasSuffix(body, "</skill>") {
		return ""
	}
	var skill struct {
		Name string `xml:"name"`
	}
	// The remaining skill body may contain unescaped Markdown or XML examples.
	end := strings.Index(body, "</name>")
	if end < 0 || end > 256 || xml.Unmarshal([]byte(body[:end+len("</name>")]+"</skill>"), &skill) != nil {
		return ""
	}
	return safeMetricName(strings.TrimSpace(skill.Name))
}

func overviewCategory(kind, role, toolName string) string {
	switch kind {
	case "system", "developer":
		return "system"
	case "tool_definition":
		return "tools"
	case "context", "request":
		return "inject"
	case "reasoning":
		return "reasoning"
	case "message":
		if role == "assistant" || role == "user" {
			return role
		}
	case "tool_call", "tool_result":
		return "tool"
	}
	return ""
}

func overviewNames(kind, role, toolName, content string) (command, skill string) {
	switch kind {
	case "tool_call":
		skill, command = toolFacts(toolName, &content)
	case "context", "request", "message":
		if kind != "message" || role == "user" {
			skill = embeddedSkill(content)
		}
	}
	return
}

// OverviewFact contains only derived fields not present on the searchable record.
type OverviewFact struct {
	Command, Skill, CallID   string
	ToolTokens, SchemaTokens int
}

func ProjectOverview(kind, name string, input, schema, callID *string) *OverviewFact {
	if kind != "tool_call" && (kind != "tool_result" || callID == nil) {
		return nil
	}
	fact := &OverviewFact{CallID: OverviewCallID(callID)}
	if kind == "tool_call" {
		fact.Skill, fact.Command = toolFacts(name, input)
		n := len(name)
		if input != nil {
			n += len(*input)
		}
		fact.ToolTokens = (n + 3) / 4
		if schema != nil {
			fact.SchemaTokens = (len(*schema) + 3) / 4
		}
	}
	return fact
}

// OverviewCallID supplies a shared opaque key to pair calls, parents and results.
func OverviewCallID(id *string) string {
	if id == nil || *id == "" {
		return ""
	}
	hash := sha256.Sum256([]byte(*id))
	return hex.EncodeToString(hash[:16])
}
