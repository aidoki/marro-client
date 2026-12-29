package adapters

import (
	"sort"
	"sync"
)

// Adapter reads one agent's local sessions.
type Adapter interface {
	Agent() string
	// List returns every local session summary, newest first.
	List() ([]Summary, error)
	// Get returns one full session or ErrNotFound.
	Get(native string) (*Session, error)
	// SourceFiles returns the provider files backing one session.
	SourceFiles(native string) []string
}

var (
	registryMu sync.RWMutex
	registry   = []Adapter{Claude{}, Codex{}}
)

// Register adds an adapter; later packages may extend the registry.
func Register(a Adapter) {
	registryMu.Lock()
	defer registryMu.Unlock()
	registry = append(registry, a)
}

// All returns the registered adapters sorted by agent id.
func All() []Adapter {
	registryMu.RLock()
	defer registryMu.RUnlock()
	out := append([]Adapter(nil), registry...)
	sort.Slice(out, func(i, j int) bool { return out[i].Agent() < out[j].Agent() })
	return out
}

// For returns the adapter of agent, or nil.
func For(agent string) Adapter {
	for _, a := range All() {
		if a.Agent() == agent {
			return a
		}
	}
	return nil
}

// Outcome reports one adapter's list result.
type Outcome struct {
	Agent           string
	Status          string // success, partial, failure
	SessionCount    int
	FailureCategory string
}

// ListAll lists every adapter, optionally restricted to agents.
func ListAll(agents []string) ([]Summary, []Outcome) {
	want := map[string]bool{}
	for _, a := range agents {
		want[a] = true
	}
	var all []Summary
	var outcomes []Outcome
	type result struct {
		agent string
		rows  []Summary
		err   error
	}
	var wg sync.WaitGroup
	adapters := All()
	results := make([]result, len(adapters))
	for i, a := range adapters {
		if len(want) > 0 && !want[a.Agent()] {
			continue
		}
		wg.Add(1)
		go func(i int, a Adapter) {
			defer wg.Done()
			rows, err := a.List()
			results[i] = result{a.Agent(), rows, err}
		}(i, a)
	}
	wg.Wait()
	for _, r := range results {
		if r.agent == "" {
			continue
		}
		o := Outcome{Agent: r.agent, Status: "success", SessionCount: len(r.rows)}
		if r.err != nil {
			o.Status, o.FailureCategory = "failure", "read_failed"
		}
		outcomes = append(outcomes, o)
		all = append(all, r.rows...)
	}
	SortByTime(all)
	return all, outcomes
}

// SortByTime orders summaries newest first, then by id.
func SortByTime(rows []Summary) {
	sort.SliceStable(rows, func(i, j int) bool {
		if !rows[i].UpdatedAt.Equal(rows[j].UpdatedAt) {
			return rows[i].UpdatedAt.After(rows[j].UpdatedAt)
		}
		return rows[i].ID < rows[j].ID
	})
}

// Get reads one session by canonical id.
func Get(id string) (*Session, error) {
	parsed, err := ParseID(id)
	if err != nil {
		return nil, err
	}
	if parsed.Host != "" {
		return nil, ErrRemote
	}
	a := For(parsed.Agent)
	if a == nil {
		return nil, ErrNotFound
	}
	return a.Get(parsed.Native)
}

// SourceFiles returns provider files for a canonical id.
func SourceFiles(id string) []string {
	parsed, err := ParseID(id)
	if err != nil || parsed.Host != "" {
		return nil
	}
	if a := For(parsed.Agent); a != nil {
		return a.SourceFiles(parsed.Native)
	}
	return nil
}
