package adapters

import (
	"fmt"
	"strings"

	"marro/core/internal/source"
)

// CheckFolderLog protects an explicitly chosen folder from being indexed
// under the wrong format. Preserve the existing readers for native roots.
func CheckFolderLog(spec *source.Definition, native string, lines [][]byte) error {
	if spec.Revision() == "" {
		return nil
	}
	switch spec.Kind() {
	case source.Pi:
		if native != "" && PiSessionID(lines) == native {
			return nil
		}
	case source.Codex:
		if native != "" && codexMeta(lines)["id"] == native {
			return nil
		}
	case source.Claude, source.Agy:
		for _, line := range lines {
			row, ok := decodeLine(line)
			if !ok || row == nil {
				continue
			}
			if spec.Kind() == source.Claude {
				if row["type"] != "user" && row["type"] != "assistant" {
					continue
				}
				sid, _ := row["sessionId"].(string)
				if asMap(row["message"]) != nil && (sid == "" || sid == native || strings.HasPrefix(native, "agent-")) {
					return nil
				}
				break
			}
			if row["type"] == "USER_INPUT" || row["type"] == "PLANNER_RESPONSE" || row["source"] == "USER_EXPLICIT" {
				return nil
			}
		}
	default:
		return nil // Snapshot readers validate their own identity.
	}
	return fmt.Errorf("log does not match %s or its native session ID", spec.Kind())
}
