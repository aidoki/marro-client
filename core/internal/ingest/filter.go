package ingest

import (
	"path/filepath"
	"strings"

	"marro/core/internal/adapters"
	"marro/core/internal/source"
)

// UUID filenames are valid only in Orca's counters directory. OMP also
// keeps change journals alongside transcripts.
func matchesAgentPath(agent, path string, spec *source.Definition) bool {
	switch spec.Kind() {
	case source.JSONL:
		ok, _ := filepath.Match(spec.Match, filepath.Base(path))
		return ok
	case source.OMP:
		return adapters.IsOMPTranscript(path)
	case source.Pi, source.Codex, source.Claude, source.Agy:
		return MatchesAgentFile(agent, filepath.Base(path))
	}
	if (agent == "codex" || agent == "pi") && adapters.IsOrcaJournal(path) {
		return true
	}
	switch agent {
	case "codex":
		if adapters.IsOrcaUsageDir(filepath.Dir(path)) {
			return adapters.IsOrcaUsage(path)
		}
	case "pi":
		if adapters.IsOMP(path) {
			return adapters.IsOMPTranscript(path)
		}
	case "agy":
		if strings.Contains(filepath.ToSlash(path), "/agy-sessions/") {
			dir := filepath.ToSlash(filepath.Dir(path))
			name := filepath.Base(path)
			return strings.HasSuffix(dir, "/.system_generated/logs") && (name == "transcript_full.jsonl" || name == "transcript.jsonl")
		}
	}
	return MatchesAgentFile(agent, filepath.Base(path))
}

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
