package briefing

import "time"

// Successful cache entries stay arrays. A failure replaces the old null marker
// with a code and timing only, never provider output or command diagnostics.
type ReviewFailure struct {
	Code, CLI   string
	At, RetryAt int64
	Attempts    int
}

type ReviewIssue struct {
	ReviewFailure
	Project    string
	Start, End int64
}

func (b *segment) recordFailure(code, cli string, now time.Time) {
	f := ReviewFailure{Code: code, CLI: cli, At: now.UnixMilli(), Attempts: 1}
	if b.failure != nil && b.failure.CLI == cli {
		f.Attempts += b.failure.Attempts
	}
	if code == "llm.timeout" || code == "llm.connection" {
		var delay time.Duration
		switch f.Attempts {
		case 1:
			delay = 3 * time.Minute
		case 2:
			delay = 9 * time.Minute
		}
		if delay > 0 && now.Add(delay).UnixMilli() <= b.end+(24*time.Hour).Milliseconds() {
			f.RetryAt = now.Add(delay).UnixMilli()
		}
	}
	b.failure = &f
}
