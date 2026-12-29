package index

import (
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestGroupRequestOnlyCurrentText(t *testing.T) {
	for _, tc := range []struct {
		raw, first string
		hints      []string
	}{
		{"[Orca: history <<<you are working inside orca, dispatched worker>>> REAL", "real", []string{"orca"}},
		{"[Orca: chat]\n<bot_profile>private</bot_profile>\nReal", "real", []string{"orca", "bot_profile"}},
		{"[Orca: incomplete <<<[cron: x]\nquoted", "", []string{"orca"}},
		{"<bot_profile>\nprivate\n</bot_profile>\nCheck", "check", []string{"bot_profile"}},
		{"[Orca: work]\nYou are working inside Orca. You are a dispatched worker.", "you are working inside orca. you are a dispatched worker.", []string{"orca", "orca_worker"}},
		{"[Orca: work]\n<environment_context>secret", "", []string{"orca"}},
		{"Explain the following [Orca: example]", "explain the following [orca: example]", nil},
	} {
		r := SessionListing{}
		var header, worker bool
		got := r.groupRequest(tc.raw, func(text string) {
			header = header || matchesMessage(text, []string{"[orca:"})
			worker = worker || matchesMessage(text, []string{"you are working inside orca", "dispatched worker"})
		})
		if header != slices.Contains(tc.hints, "orca") || worker != slices.Contains(tc.hints, "orca_worker") {
			t.Errorf("migrated conditions changed membership for %q", tc.raw)
		}
		if got != tc.first || !slices.Equal(r.OriginHints, tc.hints) {
			t.Errorf("%q got %q %v", tc.raw, got, r.OriginHints)
		}
	}
}

func TestGroupRecurringIsNotTemplate(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for i, id := range []string{"a", "b", "c", "d"} {
		ts := time.Date(2026, 12, 10+i, 9, i/3, 0, 0, time.Local).UnixMilli()
		if _, err := s.DB().Exec("INSERT INTO sessions(session_id,host_id,agent,native_id,title,started_at,updated_at) VALUES (?,'local','pi',?,'Morning headlines',?,?)", id, id, ts, ts); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := s.GroupLibrary(t.Context(), SessionFilter{}, nil, nil)
	if err != nil || len(rows) != 4 {
		t.Fatal(err)
	}
	for _, r := range rows {
		if slices.Contains(r.OriginHints, "recurring") != (r.ID != "d") || slices.Contains(r.OriginHints, "schedule_template") {
			t.Fatalf("%+v", r)
		}
	}
}
