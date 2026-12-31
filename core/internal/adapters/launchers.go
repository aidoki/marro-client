package adapters

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"marro/core/internal/source"
)

const OrcaJournalName = "agent-session-domain.db"

func IsOrcaJournal(path string) bool {
	parent := filepath.Base(filepath.Dir(path))
	return filepath.Base(path) == OrcaJournalName && (parent == "orca" || parent == ".orca")
}

var orcaUsageName = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}\.jsonl$`)

func IsOrcaUsageDir(dir string) bool {
	return strings.HasSuffix(filepath.ToSlash(dir), "/background-run-usage/codex")
}

func IsOrcaUsage(path string) bool {
	return IsOrcaUsageDir(filepath.Dir(path)) && orcaUsageName.MatchString(filepath.Base(path))
}

// Roots keeps Oh My Pi in the Pi identity space. Copies of a transcript in
// both directories must refer to the same session and message IDs.
func (p Pi) Roots() []string {
	roots := []string{p.Root()}
	if os.Getenv("MARRO_PI_HOME") == "" && os.Getenv("PI_CODING_AGENT_DIR") == "" {
		roots = append(roots, source.Paths(home(), source.OMP)...)
	}
	return roots
}

func IsOMP(path string) bool {
	return strings.Contains(filepath.ToSlash(path), "/.omp/agent/sessions/")
}

// Named worker logs sit next to changes.jsonl in a directory named after
// the parent transcript. Worker names are not globally unique.
func OMPWorkerParent(path string) string {
	if m := piFilename.FindStringSubmatch(filepath.Base(filepath.Dir(path)) + ".jsonl"); m != nil {
		return m[2]
	}
	return ""
}

func IsOMPTranscript(path string) bool {
	name := filepath.Base(path)
	return piFilename.MatchString(name) || (strings.HasSuffix(name, ".jsonl") && name != "changes.jsonl" && OMPWorkerParent(path) != "")
}
