package ingest

import (
	"bytes"
	"context"
	"fmt"
	"sort"
	"strings"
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
	agents, cmd := inventoryCommand(target)
	out, err := p.runner.Run(ctx, target.SSHAlias, cmd)
	if err != nil {
		return nil, err
	}
	return parseInventory(agents, out)
}

func inventoryCommand(target RemoteTarget) ([]string, string) {
	var agents []string
	for agent := range target.Agents {
		if agent != "opencode" {
			agents = append(agents, agent)
		}
	}
	if len(agents) == 0 {
		return nil, ":"
	}
	sort.Strings(agents)
	var script strings.Builder
	script.WriteString(scanScript)
	for i, agent := range agents {
		// NUL cannot appear in a path. Empty sections represent absent/empty roots.
		if i > 0 {
			script.WriteString("printf '\\000'\n")
		}
		root := target.Agents[agent]
		writeScanRoot(&script, agent, root)
		if agent == "codex" {
			if archive := codexArchiveRoot(root); archive != "" {
				writeScanRoot(&script, agent, archive)
			}
		} else if agent == "agy" && root == "~/.gemini/antigravity-cli" {
			writeScanRoot(&script, agent, "~/.gemini/antigravity")
			fmt.Fprintf(&script, "for d in \"$HOME/.t3/userdata/providers/antigravity\"/*/antigravity-acp; do if [ -d \"$d\" ]; then scan \"$d\" -type f %s || exit 1; fi; done\n", RemoteFindNameFilter(agent))
		}
	}
	return agents, "sh -c " + shellQuote(script.String())
}

func parseInventory(agents []string, out []byte) (map[string][]RemoteFileStat, error) {
	if len(agents) == 0 && len(out) == 0 {
		return map[string][]RemoteFileStat{}, nil
	}
	sections := bytes.Split(out, []byte{0})
	if len(sections) != len(agents) {
		return nil, fmt.Errorf("remote inventory: got %d sections, expected %d", len(sections), len(agents))
	}
	inventory := make(map[string][]RemoteFileStat, len(agents))
	for i, agent := range agents {
		files, err := parseRemoteFileList(sections[i])
		if err != nil {
			return nil, fmt.Errorf("remote inventory %s: %w", agent, err)
		}
		if agent == "codex" {
			files = preferredRollouts(files, func(r RemoteFileStat) string { return r.Path })
		}
		inventory[agent] = files
	}
	return inventory, nil
}

func writeScanRoot(script *strings.Builder, agent, root string) {
	expr := shellQuote(root)
	if strings.HasPrefix(root, "~/") {
		expr = `"$HOME/"` + shellQuote(root[2:])
	}
	fmt.Fprintf(script, "root=%s\nif [ -d \"$root\" ]; then scan \"$root\" -type f %s || exit 1; fi\n", expr, RemoteFindNameFilter(agent))
}
