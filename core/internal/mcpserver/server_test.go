package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"marro/core/internal/agentapi"
	"marro/core/internal/index"
	"marro/core/internal/snapshot"
)

// Exercise both protocol generations, JSON schemas, the app-only control
// channel and the actual Unix socket without touching a real data directory.
func TestLocalTools(t *testing.T) {
	for _, revision := range []string{"2025-11-25", "2026-07-28"} {
		t.Run(revision, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			store, err := index.Open(":memory:")
			must(err)
			defer store.Close()
			tokens := int64(0)
			cost := 0.0
			must(store.IngestBatch(ctx, index.IngestBatch{
				Sessions: []index.SessionRow{
					{SessionID: "id", NativeID: "native", Agent: "claude", HostID: "local", Cwd: "/demo", Title: "支付问题"},
					{SessionID: "claude:host=studio:native", NativeID: "native", Agent: "claude", HostID: "studio", Cwd: "/demo", Title: "支付回调", UpdatedAt: 2},
				},
				UsageEvents: []index.UsageEventRow{{UsageEventID: "evt", SessionID: "id", Agent: "claude", HostID: "local", DateLocal: time.Now().Format(time.DateOnly), TotalTokens: &tokens, RecordedCost: &cost}},
			}))
			api := agentapi.New(store, snapshot.NewBuilder(store, ""))
			mux := http.NewServeMux()
			api.Register(mux)
			dir, err := os.MkdirTemp("/tmp", "marro-mcp-*")
			must(err)
			defer os.RemoveAll(dir)
			socket := filepath.Join(dir, "core.sock")
			ln, err := net.Listen("unix", socket)
			must(err)
			srv := &http.Server{Handler: mux}
			go srv.Serve(ln)
			defer srv.Close()
			reader, writer := io.Pipe()
			defer writer.Close()
			done := make(chan struct{})
			go func() { api.ReadGrants(reader); close(done) }()
			frame := func(data string) {
				_, err := io.WriteString(writer, data+"\n")
				must(err)
				// Reading the next byte confirms the previous frame was applied.
				_, err = io.WriteString(writer, " ")
				must(err)
			}
			server, client := mcp.NewInMemoryTransports()
			session, err := newServer(socket).Connect(ctx, server, nil)
			must(err)
			defer session.Close()
			c := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
			cs, err := c.Connect(ctx, client, &mcp.ClientSessionOptions{ProtocolVersion: revision})
			must(err)
			defer cs.Close()
			list, err := cs.ListTools(ctx, nil)
			must(err)
			if len(list.Tools) != 4 || cs.InitializeResult().ProtocolVersion != revision {
				t.Fatal("unexpected capability negotiation")
			}
			for _, tool := range list.Tools {
				a := tool.Annotations
				if tool.InputSchema == nil || tool.OutputSchema == nil || a == nil || !a.ReadOnlyHint || a.OpenWorldHint == nil || *a.OpenWorldHint {
					t.Fatalf("unexpected tool %s", tool.Name)
				}
			}
			call := func(name string, args map[string]any, wantError string) string {
				t.Helper()
				r, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
				must(err)
				if len(r.Content) == 0 {
					t.Fatal("empty tool response")
				}
				result := r.Content[0].(*mcp.TextContent).Text
				if r.IsError != (wantError != "") || !strings.Contains(result, wantError) || strings.Contains(result, dir) || strings.Contains(result, "/demo") {
					t.Fatalf("%s: %s", name, result)
				}
				if !r.IsError && r.StructuredContent == nil {
					t.Fatal("missing structured output")
				}
				return result
			}
			call("get_quota", map[string]any{}, "access_denied")
			frame(fmt.Sprintf(`{"enabled":true,"search":true,"brief":true,"usage":true,"projects":["/demo"],"visibility":{"minimum":0,"paths":[]},"providers":{"codex":{"observedAt":%d,"metrics":[{"value":0,"label":"5h","unit":"%%","windowSeconds":18000}]}}}`, time.Now().Unix()))
			var quota agentapi.QuotaResult
			must(json.Unmarshal([]byte(call("get_quota", map[string]any{}, "")), &quota))
			if len(quota.Accounts) != 1 || len(quota.Accounts[0].Metrics) != 1 || quota.Accounts[0].Metrics[0].Remaining != 0 {
				t.Fatal(quota)
			}
			call("get_quota", map[string]any{"provider": "zen"}, "access_denied")
			var matches agentapi.SearchResult
			must(json.Unmarshal([]byte(call("search_sessions", map[string]any{"query": "支付"}, "")), &matches))
			if len(matches.Sessions) != 1 || matches.Sessions[0].Host != "local" {
				t.Fatal(matches)
			}
			ref := map[string]any{"session_ref": matches.Sessions[0].Ref}
			if !strings.Contains(call("get_session_brief", ref, ""), "metadata_only") {
				t.Fatal("missing coverage")
			}
			var usage agentapi.UsageResult
			must(json.Unmarshal([]byte(call("get_usage", map[string]any{}, "")), &usage))
			if usage.Totals.Tokens == nil || *usage.Totals.Tokens != 0 || usage.Totals.CostUSD == nil || *usage.Totals.CostUSD != 0 {
				t.Fatal(usage)
			}
			remote := map[string]any{"query": "支付", "host": "studio"}
			call("search_sessions", remote, "not_found")
			frame(`{"enabled":true,"search":true,"brief":true,"projects":["/demo"],"remoteProjects":[{"host":"studio","path":"/demo"}],"visibility":{"minimum":0,"paths":[]}}`)
			must(json.Unmarshal([]byte(call("search_sessions", map[string]any{"query": "支付"}, "")), &matches))
			if len(matches.Sessions) != 2 || matches.Sessions[0].Host != "studio" || matches.Sessions[1].Host != "local" {
				t.Fatal("cross-host search", matches)
			}
			must(json.Unmarshal([]byte(call("search_sessions", remote, "")), &matches))
			if len(matches.Sessions) != 1 || matches.Sessions[0].Host != "studio" {
				t.Fatal("host filter", matches)
			}
			call("get_session_brief", map[string]any{"session_ref": matches.Sessions[0].Ref}, "not_found")
			frame(`{"enabled":true,"search":true,"projects":["/demo"],"visibility":{"minimum":0,"paths":[]}}`)
			call("search_sessions", remote, "not_found")
			frame(`{"enabled":true,"search":true,"scope":"hosts","hosts":[],"visibility":{"minimum":0,"paths":[]}}`)
			call("search_sessions", remote, "access_denied")
			frame(`{"enabled":true,"search":true,"scope":"hosts","hosts":["studio"],"visibility":{"minimum":0,"paths":[]}}`)
			must(json.Unmarshal([]byte(call("search_sessions", map[string]any{"query": "支付"}, "")), &matches))
			if len(matches.Sessions) != 1 || matches.Sessions[0].Host != "studio" {
				t.Fatal("selected hosts", matches)
			}
			frame(`{"enabled":true,"search":true,"scope":"all","visibility":{"minimum":0,"paths":[]}}`)
			must(json.Unmarshal([]byte(call("search_sessions", map[string]any{"query": "支付"}, "")), &matches))
			if len(matches.Sessions) != 2 {
				t.Fatal("all hosts", matches)
			}
			frame(`{"enabled":false}`)
			call("get_session_brief", ref, "access_denied")
			must(writer.Close())
			<-done
			must(srv.Close())
			call("get_usage", map[string]any{}, "marro_unavailable")
		})
	}
}
