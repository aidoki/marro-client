package adapters

// Codex records thread settings separately from usage. A turn override expires
// at the next turn, and a response-specific tier applies to that response only.
type codexMode struct {
	threadSpeed, turnSpeed string
	persistent             bool
}

func codexSpeed(value any) string {
	switch value {
	case "fast", "priority":
		return "fast"
	case "ultrafast":
		return "ultrafast"
	case "standard", "default":
		return "standard"
	}
	return ""
}

func (m *codexMode) settings(settings map[string]any) {
	m.threadSpeed = codexSpeed(settings["service_tier"])
	if effort, ok := settings["reasoning_effort"].(string); ok {
		m.persistent = effort == "persistent"
	}
}

func (m *codexMode) turn(payload map[string]any) {
	m.turnSpeed = codexSpeed(payload["service_tier"])
	if tier := codexSpeed(payload["service_tier_for_turn"]); tier != "" {
		m.turnSpeed = tier
	}
	if effort, ok := payload["effort"].(string); ok {
		m.persistent = effort == "persistent"
	}
}

func (m codexMode) speed(payload, usage map[string]any) string {
	if tier := codexSpeed(usage["service_tier"]); tier != "" {
		return tier
	}
	if tier := codexSpeed(payload["service_tier"]); tier != "" {
		return tier
	}
	if m.turnSpeed != "" {
		return m.turnSpeed
	}
	return m.threadSpeed
}
