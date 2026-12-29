package providers

import "testing"

func TestReportUsagePi(t *testing.T) {
	s := piStream{}
	for _, line := range []string{
		`{"type":"message_end","message":{"role":"assistant","stopReason":"stop","content":[{"type":"text","text":"ok"}],"usage":{"input":7,"output":11,"cacheRead":13,"cacheWrite":17,"cost":{"total":0.000012}}}}`,
		`{"type":"agent_end","willRetry":false}`, `{"type":"agent_settled","aborted":false}`,
	} {
		event, kind, err := agentEvent([]byte(line))
		if err != nil {
			t.Fatal(err)
		}
		if err := s.read(event, kind); err != nil {
			t.Fatal(err)
		}
	}
	u := s.final.ReportUsage
	if u == nil || !u.TokensKnown || u.Input != 7 || u.Output != 11 || u.CacheRead != 13 || u.CacheWrite != 17 || u.CostUSD == nil || *u.CostUSD != 0.000012 || s.final.Usage["total_tokens"] != 18 {
		t.Fatalf("report %+v legacy %+v", u, s.final.Usage)
	}
}

func TestReportUsageClaude(t *testing.T) {
	s := claudeStream{emit: func(Event) {}}
	event, kind, err := agentEvent([]byte(`{"type":"result","is_error":false,"subtype":"success","result":"ok","total_cost_usd":0,"usage":{"input_tokens":2,"output_tokens":3,"cache_read_input_tokens":5,"cache_creation_input_tokens":7}}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.read(event, kind); err != nil {
		t.Fatal(err)
	}
	u := s.final.ReportUsage
	if u == nil || !u.TokensKnown || u.Input != 2 || u.Output != 3 || u.CacheRead != 5 || u.CacheWrite != 7 || u.CostUSD == nil || *u.CostUSD != 0 || s.final.Usage["total_tokens"] != 5 {
		t.Fatalf("report %+v legacy %+v", u, s.final.Usage)
	}
}

func TestReportUsageCodex(t *testing.T) {
	s := codexStream{text: "ok", emit: func(Event) {}}
	event, kind, err := agentEvent([]byte(`{"type":"turn.completed","usage":{"input_tokens":100,"cached_input_tokens":80,"cache_write_input_tokens":5,"output_tokens":30,"reasoning_output_tokens":10}}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.read(event, kind); err != nil {
		t.Fatal(err)
	}
	u := s.final.ReportUsage
	if u == nil || !u.TokensKnown || u.Input != 15 || u.Output != 30 || u.CacheRead != 80 || u.CacheWrite != 5 || u.CostUSD != nil || s.final.Usage["total_tokens"] != 130 {
		t.Fatalf("report %+v legacy %+v", u, s.final.Usage)
	}
	event["usage"].(map[string]any)["cached_input_tokens"] = float64(101)
	if codexReportUsage(event).TokensKnown {
		t.Fatal("invalid cache counts accepted")
	}
}

func TestReportUsageOpenCode(t *testing.T) {
	s := openCodeStream{}
	s.text.WriteString("ok")
	if err := s.read([]byte(`{"type":"step_finish","part":{"type":"step-finish","reason":"stop","cost":0.125,"tokens":{"input":11,"output":7,"reasoning":3,"total":24,"cache":{"read":2,"write":1}}}}`)); err != nil {
		t.Fatal(err)
	}
	u := s.report
	if u == nil || !u.TokensKnown || u.Input != 11 || u.Output != 10 || u.CacheRead != 2 || u.CacheWrite != 1 || u.CostUSD == nil || *u.CostUSD != 0.125 || s.usage["total_tokens"] != 18 {
		t.Fatalf("report %+v legacy %+v", u, s.usage)
	}
	s = openCodeStream{v2: true, sessionID: "ses_123"}
	s.text.WriteString("ok")
	if err := s.verifyExport([]byte(`{"info":{"id":"ses_123","outcome":"succeeded"},"messages":[{"type":"assistant","finish":"stop","time":{"completed":1},"content":[{"type":"text","text":"ok"}],"cost":0,"tokens":{"input":3,"output":5,"reasoning":2,"total":26,"cache":{"read":7,"write":11}}}]}`)); err != nil {
		t.Fatal(err)
	}
	u = s.report
	if u == nil || !u.TokensKnown || u.Input != 3 || u.Output != 5 || u.CacheRead != 7 || u.CacheWrite != 11 || u.CostUSD == nil || *u.CostUSD != 0 || s.usage["total_tokens"] != 26 {
		t.Fatalf("report %+v legacy %+v", u, s.usage)
	}
}

func TestReportUsageMissingFields(t *testing.T) {
	u := reportUsage(nil, nil, nil, nil, 0.004)
	if u.TokensKnown || u.CostUSD == nil || *u.CostUSD != 0.004 {
		t.Fatalf("cost only %+v", u)
	}
	u = reportUsage(0.0, 0.0, nil, nil, nil)
	if !u.TokensKnown || u.CostUSD != nil {
		t.Fatalf("zero tokens %+v", u)
	}
	u = reportUsage(1.0, 1.2, nil, nil, -0.5)
	if u.TokensKnown || u.CostUSD != nil {
		t.Fatalf("invalid fields %+v", u)
	}
}

func TestReportUsagePiCustomProviderPrice(t *testing.T) {
	p := textAgentFixture(t, "pi", `
case "$*" in
 *--help*) echo '--no-tools --no-extensions --no-mcp --no-skills --no-prompt-templates --no-themes --no-context-files --no-session --no-approve --offline --mode --print --model --system-prompt --append-system-prompt'; exit 0;;
esac
cat >/dev/null
printf '{"type":"message_end","message":{"role":"assistant","stopReason":"stop","content":[{"type":"text","text":"ok"}],"usage":{"input":0,"output":0,"cacheRead":%s,"cost":{"total":%s}}}}\n' "$MARRO_TEST_READ" "$MARRO_TEST_PRICE"
echo '{"type":"agent_end","willRetry":false}'
echo '{"type":"agent_settled","aborted":false}'
`)
	for _, tc := range []struct {
		extension, read, price string
		known                  bool
	}{
		{"", "11", "0", true},
		{"custom", "11", "0", false},
		{"custom", "0", "0", true},
		{"custom", "11", "0.005", true},
	} {
		t.Setenv("MARRO_TEST_READ", tc.read)
		t.Setenv("MARRO_TEST_PRICE", tc.price)
		p.piProviderExtension = tc.extension
		reply, err := p.Complete(t.Context(), []Message{{Role: "user", Content: "test"}})
		u := reply.ReportUsage
		if err != nil || u == nil || !u.TokensKnown || (u.CostUSD != nil) != tc.known {
			t.Fatalf("case %+v got %+v err %v", tc, u, err)
		}
	}
}
