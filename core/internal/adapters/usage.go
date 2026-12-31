package adapters

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"time"
)

// TokenUsage is recorded session consumption with provider counter meanings.
type TokenUsage struct {
	Daily                   map[string]TokenUsage `json:"-"`
	InputTokens             *int64                `json:"input_tokens"`
	OutputTokens            *int64                `json:"output_tokens"`
	CacheReadTokens         *int64                `json:"cache_read_tokens"`
	CacheWriteTokens        *int64                `json:"cache_write_tokens"`
	ReasoningTokens         *int64                `json:"reasoning_tokens"`
	TotalTokens             *int64                `json:"total_tokens"`
	Method                  string                `json:"method"`
	Status                  string                `json:"status"`
	RecordCount             int64                 `json:"record_count"`
	UpdatedAt               *time.Time            `json:"updated_at"`
	InputIncludesCache      *bool                 `json:"input_includes_cache"`
	OutputIncludesReasoning *bool                 `json:"output_includes_reasoning"`
}

type HourlyBreakdown struct {
	Input     *int64 `json:"input,omitempty"`
	Output    *int64 `json:"output,omitempty"`
	CacheRead *int64 `json:"cache_read,omitempty"`
}

type MinuteBreakdown struct {
	HourlyBreakdown
	Total *int64 `json:"total,omitempty"`
}

// PricedUsage groups deduplicated counters with the same model and cost evidence.
type PricedUsage struct {
	TokenUsage
	Date            string
	MinuteBreakdown map[int]MinuteBreakdown
	HourlyTokens    map[int]int64
	HourlyBreakdown map[int]HourlyBreakdown
	Model, Provider *string
	Estimate        map[string]float64
}

type usageSample struct {
	id                                               string
	model, provider                                  *string
	speed                                            string
	persistent                                       bool
	estimate                                         map[string]float64
	in, out, cacheRead, cacheWrite, reasoning, total *int64
	at                                               *time.Time
}

func (s usageSample) fields() []*int64 {
	return []*int64{s.in, s.out, s.cacheRead, s.cacheWrite, s.reasoning, s.total}
}

func codexSample(v any, at *time.Time) *usageSample {
	m := asMap(v)
	s := &usageSample{in: jsonCount(m["input_tokens"]), out: jsonCount(m["output_tokens"]),
		cacheRead: jsonCount(m["cached_input_tokens"]), cacheWrite: jsonCount(m["cache_write_input_tokens"]),
		reasoning: jsonCount(m["reasoning_output_tokens"]), total: jsonCount(m["total_tokens"]), at: at}
	return nonEmpty(s)
}

func claudeSample(v any, at *time.Time) *usageSample {
	m := asMap(v)
	s := &usageSample{in: jsonCount(m["input_tokens"]), out: jsonCount(m["output_tokens"]),
		cacheRead: jsonCount(m["cache_read_input_tokens"]), cacheWrite: jsonCount(m["cache_creation_input_tokens"]), at: at}
	if s = nonEmpty(s); s != nil && s.in != nil && s.out != nil && s.cacheRead != nil && s.cacheWrite != nil {
		s.total = ptr(*s.in + *s.out + *s.cacheRead + *s.cacheWrite)
	}
	return s
}

func nonEmpty(s *usageSample) *usageSample {
	for _, f := range s.fields() {
		if f != nil {
			return s
		}
	}
	return nil
}

// ReadTokenUsage aggregates recorded usage from a native Session source.
func ReadTokenUsage(agent, path, native string) TokenUsage {
	return readUsage(agent, path, native, nil)
}

func readUsage(agent, path, native string, collect func([]usageSample)) TokenUsage {
	u, _ := readUsageChecked(agent, path, native, collect)
	return u
}

func readUsageChecked(agent, path, native string, collect func([]usageSample)) (TokenUsage, error) {
	empty := TokenUsage{Method: "deduplicated", Status: "unavailable"}
	if agent == "dsh" && path != "" {
		return readDshTokenUsage(path, native, collect), nil
	}
	if agent == "opencode" && path != "" {
		return (OpenCode{Path: path}).readTokenUsage(native, collect)
	}
	if path == "" || (agent != "codex" && agent != "claude" && agent != "pi" && agent != "agy") {
		return empty, nil
	}
	f, err := openUsageSource(path)
	if err != nil {
		return empty, err
	}
	defer f.Close()
	return usageFromReader(agent, native, f, collect)
}

// CodexBaseline belongs to one committed file prefix. A caller consumes it
// exactly once. If processing fails, the next read must reconstruct the prefix.
type CodexBaseline struct {
	model, provider            *string
	mode                       codexMode
	cumulative, inherited      *usageSample
	forked, haveMeta, unpriced bool
	forkStart                  *time.Time
	settled                    map[string]bool
	checkpointSeq              int
	previousCost               float64
}

var ErrReprice = errors.New("cumulative cost needs earlier events")

func CodexUsage(r io.Reader, native string, mtime time.Time, base *CodexBaseline) ([]UsageFact, *CodexBaseline, error) {
	if base == nil {
		base = &CodexBaseline{}
	}
	facts, err := usageFacts("codex", mtime, func(collect func([]usageSample)) (TokenUsage, error) {
		return readCounters("codex", native, r, collect, base)
	})
	if err != nil || base.settled == nil || len(base.settled) > 8192 {
		base = nil
	}
	return facts, base, err
}
func usageFromReader(agent, native string, f io.Reader, collect func([]usageSample)) (TokenUsage, error) {
	return readCounters(agent, native, f, collect, nil)
}
func readCounters(agent, native string, f io.Reader, collect func([]usageSample), base *CodexBaseline) (TokenUsage, error) {
	empty := TokenUsage{Method: "deduplicated", Status: "unavailable"}
	var model, provider *string
	var mode codexMode
	var claudeResult map[string]any
	var claudeParent string
	claudeOwners := map[string]string{}
	var previousCost float64
	var pricedUntil int
	var cumulative, inherited *usageSample
	var forked, haveMeta bool
	var forkStart *time.Time
	var dated []usageSample
	settled := map[string]bool{}
	entries := map[string]usageSample{}
	var order []string
	partial, unidentified := false, false
	var updated *time.Time
	var checkpointSeq int
	if base != nil && base.settled != nil {
		model, provider = base.model, base.provider
		mode = base.mode
		cumulative, inherited = base.cumulative, base.inherited
		forked, haveMeta, forkStart = base.forked, base.haveMeta, base.forkStart
		settled, checkpointSeq, previousCost = base.settled, base.checkpointSeq, base.previousCost
	}
	add := func(id string, s *usageSample) {
		s.id = id
		s.model, s.provider = model, provider
		if settled[id] {
			return
		}
		if s.at != nil {
			updated = s.at
		}
		if id == "" {
			unidentified = true
			return
		}
		if _, ok := entries[id]; !ok {
			order = append(order, id)
		}
		entries[id] = *s
	}
	snapshot := func(s, last *usageSample) {
		// A fork's first thread counter can include the parent's full history.
		// Only the response/last counter (or earlier own responses) belongs to
		// this child. Normalize every subsequent checkpoint to this same base.
		if forked && inherited == nil {
			base := *s
			if len(order) > 0 {
				for _, id := range order {
					base = subtractUsage(base, entries[id])
				}
			} else if last != nil {
				base = subtractUsage(base, *last)
			}
			if !hasNegativeUsage(base) && positiveUsage(base) {
				inherited = &base
			} else {
				inherited = &usageSample{}
			}
		}
		if inherited != nil && positiveUsage(*inherited) {
			normalized := subtractUsage(*s, *inherited)
			if hasNegativeUsage(normalized) {
				partial = true
				return
			}
			s = &normalized
		}
		checkpointSeq++
		s.model, s.provider = model, provider
		// A copied or replayed older checkpoint cannot create fresh consumption.
		if cumulative != nil && s.total != nil && cumulative.total != nil && *s.total < *cumulative.total {
			partial = true
			return
		}
		delta := *s
		delta.estimate = nil
		if cumulative != nil {
			delta = subtractUsage(delta, *cumulative)
		}

		// A checkpoint already includes the response records since the previous
		// checkpoint. Keep their original dates and date only the residual here.
		residual := delta
		for _, id := range order {
			residual = subtractUsage(residual, entries[id])
		}
		if !hasNegativeUsage(residual) {
			for _, id := range order {
				dated = append(dated, entries[id])
			}
		} else {
			partial = true
			// A revised category can decrease while the overall total rises.
			// Its increase is unknown; never return a negative daily charge.
			residual = delta
			for _, field := range residual.fields() {
				if field != nil && *field < 0 {
					*field = 0
				}
			}
		}
		if positiveUsage(residual) {
			residual.id = fmt.Sprintf("ckpt:%d", checkpointSeq)
			dated = append(dated, residual)
		}
		if cost, ok := s.estimate["total"]; collect != nil && ok && cost >= previousCost {
			allocateRemainingCost(dated[pricedUntil:], cost-previousCost)
			previousCost, pricedUntil = cost, len(dated)
		}
		for _, id := range order {
			settled[id] = true
		}
		clear(entries)
		order = order[:0]
		cumulative, unidentified = s, false
	}
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 64<<10), maxLineBytes)
	for scanner.Scan() {
		line := scanner.Bytes()
		// Most rollout bytes are transcript text. Avoid decoding those records.
		if agent == "codex" && !bytes.Contains(line, []byte("token_count")) && !bytes.Contains(line, []byte("token_usage_record")) &&
			!bytes.Contains(line, []byte("session_meta")) && (collect == nil || (!bytes.Contains(line, []byte("turn_context")) &&
			!bytes.Contains(line, []byte("thread_settings_applied")))) {
			continue
		}
		row, ok := decodeLine(line)
		if !ok {
			partial = true
			continue
		}
		if row == nil {
			continue
		}
		at := ParseTime(row["timestamp"])
		payload := asMap(row["payload"])
		switch agent {
		case "codex":
			if row["type"] == "session_meta" {
				if haveMeta {
					continue
				}
				haveMeta = true
				forked = boundedString(payload, "forked_from_id") != nil || boundedString(asMap(payload["history_base"]), "thread_id") != nil
				if forked {
					forkStart = ParseTime(payload["timestamp"])
					if forkStart == nil {
						forkStart = at
					}
				}
				provider = trimmedBoundedString(payload, "model_provider")
				model = trimmedBoundedString(payload, "model")
			}
			if forkStart != nil && at != nil && at.Before(*forkStart) {
				continue
			}
			if thread, _ := payload["thread_id"].(string); thread != "" && thread != native {
				continue
			}
			if row["type"] == "event_msg" && payload["type"] == "thread_settings_applied" {
				mode.settings(asMap(payload["thread_settings"]))
				continue
			}
			if row["type"] == "turn_context" {
				mode.turn(payload)
				if v := codexTurnModel(payload); v != nil {
					model = v
				}
			}
			if row["type"] == "token_usage_record" {
				if v := trimmedBoundedString(payload, "model"); v != nil {
					model = v
				}
				speed := mode.speed(payload, asMap(payload["usage"]))
				last := codexSample(payload["usage"], at)
				if s := last; s != nil {
					s.speed, s.persistent = speed, mode.persistent
					s.estimate = recordedCost(asMap(payload["usage"])["cost_usd"])
					id, _ := payload["response_id"].(string)
					add(id, s)
				}
				if s := codexSample(payload["thread_token_usage"], at); s != nil {
					s.speed, s.persistent = speed, mode.persistent
					s.estimate = recordedCost(asMap(payload["thread_token_usage"])["cost_usd"])
					snapshot(s, last)
				}
			} else if row["type"] == "event_msg" && payload["type"] == "token_count" {
				info := asMap(payload["info"])
				if s := codexSample(info["total_token_usage"], at); s != nil {
					s.speed, s.persistent = mode.speed(payload, asMap(info["last_token_usage"])), mode.persistent
					snapshot(s, codexSample(info["last_token_usage"], at))
				} else if codexSample(info["last_token_usage"], at) != nil {
					unidentified = true
				}
			}
		case "pi":
			if row["type"] == "session" && boundedString(row, "parentSession") != nil {
				forkStart = at
			}
			if forkStart != nil && at != nil && at.Before(*forkStart) {
				continue
			}
			if row["type"] == "model_change" {
				piApplyModel(&provider, &model, row, "modelId")
			}
			msg := asMap(row["message"])
			piApplyModel(&provider, &model, msg, "model")
			// OMP writes auxiliary model calls (e.g. title generation) as
			// separate entries. They share the message ID namespace.
			auxiliary := row["type"] == "model_usage"
			summary := row["type"] == "compaction" || row["type"] == "branch_summary" || auxiliary
			if !summary && (row["type"] != "message" || msg["role"] != "assistant") {
				continue
			}
			raw := msg["usage"]
			if summary {
				raw = row["usage"]
			}
			m := asMap(raw)
			s := nonEmpty(&usageSample{in: jsonCount(m["input"]), out: jsonCount(m["output"]), cacheRead: jsonCount(m["cacheRead"]),
				cacheWrite: jsonCount(m["cacheWrite"]), total: jsonCount(m["totalTokens"]), reasoning: piReasoningTokens(m), at: at})
			if s != nil {
				s.estimate = recordedCost(m["cost"])
				id, _ := row["id"].(string)
				prevProvider, prevModel := provider, model
				if auxiliary {
					piApplyModel(&provider, &model, row, "model", "modelId")
				}
				add(id, s)
				provider, model = prevProvider, prevModel
			}
		case "claude":
			if parent := boundedString(asMap(row["forkedFrom"]), "sessionId"); parent != nil && *parent != native {
				claudeParent = *parent
			}
			if row["type"] == "result" && (row["session_id"] == nil || row["session_id"] == native) {
				claudeResult = row
				continue
			}
			msg := asMap(row["message"])
			if row["type"] != "assistant" || msg["role"] != "assistant" {
				continue
			}
			claudeResult = nil
			claudeApplyModel(&provider, &model, row, msg)
			if s := claudeSample(msg["usage"], at); s != nil {
				switch asMap(msg["usage"])["speed"] {
				case "fast":
					s.speed = "fast"
				case "standard":
					s.speed = "standard"
				}
				s.estimate = recordedCost(row["costUSD"])
				id, _ := msg["id"].(string)
				claudeOwners[id], _ = row["sessionId"].(string)
				add(id, s)
			}
		case "agy":
			if row["type"] != "PLANNER_RESPONSE" {
				continue
			}
			stepAt := ParseTime(row["created_at"])
			if stepAt == nil {
				stepAt = at
			}
			if s := agySample(row, stepAt); s != nil {
				model = trimmedBoundedString(row, "model")
				if model != nil {
					provider = agyProviderForModel(*model)
				}
				s.estimate = recordedCost(row["cost_usd"])
				id := agyStepKey(row["step_index"])
				add(id, s)
			}
		}
	}
	if scanner.Err() != nil {
		return empty, scanner.Err()
	}
	if base != nil {
		if base.unpriced && pricedUntil > 0 {
			return empty, ErrReprice
		}
		// An unmatched response can be revised or absorbed by the next checkpoint.
		// Reconcile that boundary with a full replay instead of keeping a stale row.
		if len(order) > 0 {
			base.settled = nil
		} else {
			base.model, base.provider = model, provider
			base.mode = mode
			base.cumulative, base.inherited = cumulative, inherited
			base.forked, base.haveMeta, base.forkStart = forked, haveMeta, forkStart
			base.settled, base.checkpointSeq, base.previousCost = settled, checkpointSeq, previousCost
			base.unpriced = base.unpriced || pricedUntil < len(dated)
		}
	}
	var samples []usageSample
	if cumulative != nil {
		samples = append(samples, *cumulative)
	}
	for _, id := range order {
		if claudeParent != "" && claudeOwners[id] == claudeParent {
			continue
		}
		samples = append(samples, entries[id])
		dated = append(dated, entries[id])
	}
	if collect != nil {
		if claudeResult != nil {
			applyClaudeResultCosts(dated, claudeResult)
		}
		collect(dated)
	}
	u := summarizeTokenUsage(agent, samples, cumulative, updated, partial || unidentified)
	if cumulative != nil && len(order) > 0 {
		u.UpdatedAt = updated
	}
	u.Daily = dailyTokenUsage(agent, dated)
	return u, nil
}

func subtractUsage(value, covered usageSample) usageSample {
	sub := func(v, c *int64) *int64 {
		if v == nil || c == nil {
			return v
		}
		return ptr(*v - *c)
	}
	return usageSample{in: sub(value.in, covered.in), out: sub(value.out, covered.out),
		cacheRead: sub(value.cacheRead, covered.cacheRead), cacheWrite: sub(value.cacheWrite, covered.cacheWrite),
		reasoning: sub(value.reasoning, covered.reasoning), total: sub(value.total, covered.total), at: value.at, model: value.model, provider: value.provider,
		speed: value.speed, persistent: value.persistent}
}

func hasNegativeUsage(s usageSample) bool {
	for _, n := range s.fields() {
		if n != nil && *n < 0 {
			return true
		}
	}
	return false
}

func positiveUsage(s usageSample) bool {
	for _, n := range s.fields() {
		if n != nil && *n > 0 {
			return true
		}
	}
	return false
}

func dailyTokenUsage(agent string, samples []usageSample) map[string]TokenUsage {
	byDay := map[string][]usageSample{}
	for _, s := range samples {
		if s.at == nil {
			continue
		}
		day := s.at.Format(time.DateOnly)
		byDay[day] = append(byDay[day], s)
	}
	daily := make(map[string]TokenUsage, len(byDay))
	for day, records := range byDay {
		daily[day] = summarizeTokenUsage(agent, records, nil, nil, false)
	}
	return daily
}

func summarizeTokenUsage(agent string, samples []usageSample, cumulative *usageSample, updated *time.Time, partial bool) TokenUsage {
	empty := TokenUsage{Method: "deduplicated", Status: "unavailable"}
	if len(samples) == 0 {
		if partial {
			empty.Status = "partial"
		}
		return empty
	}
	sum := func(pick func(usageSample) *int64) *int64 {
		var total int64
		known := 0
		for _, s := range samples {
			if v := pick(s); v != nil {
				if *v > 9007199254740991-total {
					partial = true
					return nil
				}
				total += *v
				known++
			}
		}
		if known == 0 {
			return nil
		}
		if known != len(samples) {
			partial = true
		}
		return &total
	}
	u := TokenUsage{
		InputTokens:      sum(func(s usageSample) *int64 { return s.in }),
		OutputTokens:     sum(func(s usageSample) *int64 { return s.out }),
		CacheReadTokens:  sum(func(s usageSample) *int64 { return s.cacheRead }),
		CacheWriteTokens: sum(func(s usageSample) *int64 { return s.cacheWrite }),
		ReasoningTokens:  sum(func(s usageSample) *int64 { return s.reasoning }),
		TotalTokens:      sum(func(s usageSample) *int64 { return s.total }),
		Method:           "deduplicated", RecordCount: int64(len(samples)), UpdatedAt: updated,
	}
	if agent == "codex" || agent == "claude" {
		u.OutputIncludesReasoning = ptr(true)
		u.InputIncludesCache = ptr(agent == "codex")
	} else if agent == "agy" || agent == "dsh" {
		u.InputIncludesCache = ptr(false)
	}
	if u.TotalTokens == nil {
		partial = true
	}
	if cumulative != nil {
		u.Method, u.UpdatedAt = "provider_total", cumulative.at
	}
	u.Status = "recorded"
	if partial {
		u.Status = "partial"
	}
	return u
}
