package outcome

import (
	"regexp"
	"strings"
)

var (
	reNonZeroExit  = regexp.MustCompile(`\b(?:exit status|exited with code)\s+[1-9]\d*\b`)
	reFailedCount  = regexp.MustCompile(`\b[1-9]\d*\s+failed\b`)
	reZeroFailed   = regexp.MustCompile(`\b0\s+failed\b`)
	rePassedCount  = regexp.MustCompile(`\b[1-9]\d*\s+passed\b`)
	reGoFailLine   = regexp.MustCompile(`(?m)^fail\t`)
	reGoPassLine   = regexp.MustCompile(`(?m)^ok\s+\S+`)
	reAllTestsPass = regexp.MustCompile(`\b(?:all\s+)?tests\s+passed\b`)
)

// ClassifyTestOutput classifies explicit test runner evidence into "failed", "passed", or "".
// Generic shell commands exiting 0 (e.g. "git status\nexit status 0") return "" so they NEVER
// overwrite an earlier test failure. Failure signals always take precedence over pass signals.
func ClassifyTestOutput(kind string, isError bool, content string) string {
	if kind != "tool_result" && kind != "error" {
		return ""
	}
	if IsTestFailText(content) {
		return "failed"
	}
	if kind == "error" || isError {
		if IsCommandErrorText(content) || kind == "error" {
			return "failed"
		}
	}
	if IsTestPassText(content) {
		return "passed"
	}
	return ""
}

// IsTestFailText reports whether output contains explicit test failure signals.
func IsTestFailText(content string) bool {
	low := strings.ToLower(content)
	if reFailedCount.MatchString(low) || reGoFailLine.MatchString(low) {
		return true
	}
	return strings.Contains(low, "--- fail:") ||
		strings.Contains(low, "assertionerror") ||
		strings.Contains(low, "tests failed") ||
		strings.Contains(low, "panic:")
}

// IsCommandErrorText reports generic command execution errors (non-zero exit or error prefix).
func IsCommandErrorText(content string) bool {
	if IsTestFailText(content) {
		return true
	}
	low := strings.ToLower(content)
	return reNonZeroExit.MatchString(low) || strings.Contains(low, "error:")
}

// IsTestPassText reports explicit test runner pass signals with NO failure or non-zero exit signals.
// Bare "exit status 0" from unrelated commands like `git status` deliberately returns false.
func IsTestPassText(content string) bool {
	if IsCommandErrorText(content) {
		return false
	}
	low := strings.ToLower(content)
	if reGoPassLine.MatchString(low) ||
		reZeroFailed.MatchString(low) ||
		rePassedCount.MatchString(low) ||
		reAllTestsPass.MatchString(low) {
		return true
	}
	return strings.Contains(low, "--- pass:")
}

// IsFailText is a convenience alias matching test or command failure signals.
func IsFailText(content string) bool { return IsCommandErrorText(content) }

// IsPassText is a convenience alias matching explicit test pass signals.
func IsPassText(content string) bool { return IsTestPassText(content) }
