package ingest

import (
	"bytes"
	"context"
	"fmt"
	"sort"
	"strings"

	"marro/core/internal/source"
)

// Detect the host's tools once per inventory. GNU find already has the metadata.
// Elsewhere let find batch paths into a single stat invocation per argument block.
// Keep real tabs in the stat formats (neither dialect requires escape processing).
const scanScript = `
export LC_ALL=C
if find . -prune -printf '%T@' >/dev/null 2>&1; then
    scan() { find "$@" -printf '%D:%i\t%s\t%T@\t%p\n'; }
elif stat -c '%Y' . >/dev/null 2>&1; then
    fmt='%d:%i	%s	%.9Y	%n'
    case $(stat -c '%.9Y' . 2>/dev/null) in
        ''|*[!0-9.]*) fmt='%d:%i	%s	%Y	%n' ;;
    esac
    scan() { find "$@" -exec stat -c "$fmt" {} +; }
else
    fmt='%d:%i	%z	%Fm	%N'
    case $(stat -f '%Fm' . 2>/dev/null) in
        ''|*[!0-9.]*) fmt='%d:%i	%z	%m	%N' ;;
    esac
    scan() { find "$@" -exec stat -f "$fmt" {} +; }
fi
`

func (p *SSHPuller) scanRoots(ctx context.Context, target RemoteTarget) (map[string][]RemoteFileStat, error) {
	plan, cmd := p.inventoryCommand(target)
	out, err := p.runner.Run(ctx, target.SSHAlias, cmd)
	if err != nil {
		return nil, err
	}
	return parseInventory(plan, out)
}

// Keep a section for each binding, even when multiple formats share an agent.
// A non-default target retains its explicit scope. Additional directories must
// be opted into on that host, never inherited from the local machine.
func defaultRemoteRoots(target RemoteTarget) []SourceRoot {
	var agents []string
	for agent := range target.Agents {
		if agent != "opencode" {
			agents = append(agents, agent)
		}
	}
	sort.Strings(agents)
	var plan []SourceRoot
	defaults := source.DefaultAgents()
	for _, agent := range agents {
		root := target.Agents[agent]
		add := func(path string, spec *source.Definition) {
			plan = append(plan, SourceRoot{target.HostID, agent, path, spec})
			if agent == "codex" && (spec == nil || spec.Kind() == source.Codex) {
				if archive := codexArchiveRoot(path); archive != "" {
					plan = append(plan, SourceRoot{target.HostID, agent, archive, spec})
				}
			}
		}
		if root != defaults[agent] || root == "" {
			add(root, nil)
			continue
		}
		for i := range source.Builtin.Sources {
			spec := &source.Builtin.Sources[i]
			if spec.Agent() != agent {
				continue
			}
			for _, path := range spec.Roots {
				add(path, spec)
			}
		}
	}
	return plan
}

func (p *SSHPuller) inventoryCommand(target RemoteTarget) ([]SourceRoot, string) {
	plan := defaultRemoteRoots(target)
	if p.collector != nil && target.HostID != "" && target.HostID != "local" {
		plan = append(plan, CatalogRoots(p.collector.catalog.Load(), target.HostID)...)
	}
	if len(plan) == 0 {
		return nil, ":"
	}
	var script strings.Builder
	script.WriteString(scanScript)
	for i, r := range plan {
		if i > 0 {
			script.WriteString("printf '\\000'\n")
		}
		writeScanRoot(&script, r)
	}
	return plan, "sh -c " + shellQuote(script.String())
}

func parseInventory(plan []SourceRoot, out []byte) (map[string][]RemoteFileStat, error) {
	if len(plan) == 0 && len(out) == 0 {
		return map[string][]RemoteFileStat{}, nil
	}
	sections := bytes.Split(out, []byte{0})
	if len(sections) != len(plan) {
		return nil, fmt.Errorf("remote inventory: got %d sections, expected %d", len(sections), len(plan))
	}
	inventory := make(map[string][]RemoteFileStat)
	for i, r := range plan {
		files, err := parseRemoteFileList(sections[i])
		if err != nil {
			return nil, fmt.Errorf("remote inventory %s: %w", r.Agent, err)
		}
		for i := range files {
			files[i].Spec = r.Spec
			if r.Spec.Revision() != "" {
				files[i].root = r.Root
			}
		}
		agent := r.Agent
		if r.Spec.Kind() == source.OrcaCodex || r.Spec.Kind() == source.OrcaPi {
			// Neither a database nor its WAL may enter the JSONL tar reader.
			agent = orcaJournalFiles + agent
		}
		inventory[agent] = append(inventory[agent], files...)
	}
	for agent, files := range inventory {
		if !strings.HasPrefix(agent, orcaJournalFiles) {
			inventory[agent] = preferredSources(agent, files)
		}
	}
	return inventory, nil
}

func writeScanRoot(script *strings.Builder, r SourceRoot) {
	expr := shellQuote(r.Root)
	if strings.HasPrefix(r.Root, "~/") {
		expr = `"$HOME/"` + shellQuote(r.Root[2:])
	}
	fmt.Fprintf(script, "root=%s\n", expr)
	filter := RemoteFindNameFilter(r.Agent)
	switch r.Spec.Kind() {
	case source.Accounts:
		fmt.Fprintf(script, `for acct in "$root"/*; do
    if [ -L "$acct" ] || [ -L "$acct/home" ]; then continue; fi
    for d in "$acct/home/sessions" "$acct/home/archived_sessions"; do
        if [ -d "$d" ] && [ ! -L "$d" ]; then scan "$d" -type f %s || exit 1; fi
    done
done
`, filter)
		return
	case source.T3:
		fmt.Fprintf(script, `for parent in "$root"/*; do
    d="$parent/antigravity-acp"
    if [ ! -L "$parent" ] && [ -d "$d" ] && [ ! -L "$d" ]; then scan "$d" -type f %s || exit 1; fi
done
`, filter)
		return
	case source.OrcaCodex, source.OrcaPi:
		script.WriteString(`if [ -f "$root" ] && [ ! -L "$root" ]; then
    scan "$root" -type f || exit 1
    if [ -f "$root-wal" ]; then scan "$root-wal" -type f; fi
fi
`)
		return
	case source.Counters:
		filter = `-name '*.jsonl'`
	case source.JSONL:
		filter = "-name " + shellQuote(r.Spec.Match)
	}
	fmt.Fprintf(script, "if [ -d \"$root\" ]; then scan \"$root\" -type f %s || exit 1; fi\n", filter)
}
