package ingest

import "strings"

// MatchesAgentFile reports whether a base filename belongs to the given agent's session logs.
func MatchesAgentFile(agent, filename string) bool {
	if agent == "opencode" {
		return filename == openCodeFilename() || filename == openCodeFilename()+"-wal"
	}
	isJSONL := strings.HasSuffix(filename, ".jsonl") ||
		strings.HasSuffix(filename, ".jsonl.gz") ||
		strings.HasSuffix(filename, ".jsonl.zst")
	if !isJSONL {
		return false
	}
	switch agent {
	case "codex":
		return strings.HasPrefix(filename, "rollout-")
	case "claude", "pi":
		return true
	case "agy":
		return strings.HasPrefix(filename, "transcript")
	default:
		return false
	}
}

// RemoteFindNameFilter returns the POSIX find -name filter matching MatchesAgentFile.
func RemoteFindNameFilter(agent string) string {
	switch agent {
	case "codex":
		return `\( -name 'rollout-*.jsonl' -o -name 'rollout-*.jsonl.gz' -o -name 'rollout-*.jsonl.zst' \)`
	case "agy":
		return `\( -name 'transcript*.jsonl' -o -name 'transcript*.jsonl.gz' -o -name 'transcript*.jsonl.zst' \)`
	default:
		return `\( -name '*.jsonl' -o -name '*.jsonl.gz' -o -name '*.jsonl.zst' \)`
	}
}
