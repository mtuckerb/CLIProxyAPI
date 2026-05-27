package auth

import (
	"net/http"
	"strings"
	"testing"
)

// Pinning tests for Anthropic "Usage credits are required for long context
// requests." handling. This 429 is per-request (the prompt exceeded the plan
// long-context cap), not per-credential, so:
//   - isLongContextCreditsError matches it (substring-based, distinctive enough
//     not to collide with other rate_limit_error variants).
//   - isRequestInvalidError returns true so the retry/rotate loop bails fast
//     instead of trying the next auth (which would hit the same wall).
//   - The 429 cooldown / Quota.Exceeded marking is skipped at the call sites
//     in MarkResult and applyAuthFailureState so the auth stays usable for
//     smaller follow-up requests.
//
// See openbrain handoff 2026-05-27 + the error log
// /data/cliproxyapi/.cli-proxy-api/logs/error-v1-chat-completions-2026-05-27T*.log
// for the original observation.

func TestIsLongContextCreditsError_MatchesAnthropicRateLimitBody(t *testing.T) {
	// Exact body shape captured 2026-05-27 06:49 EDT.
	body := `{"type":"error","error":{"type":"rate_limit_error","message":"Usage credits are required for long context requests."},"request_id":"req_011CbSwfh9us7thdsr4LkuWy"}`
	if !isLongContextCreditsError(body) {
		t.Fatalf("expected isLongContextCreditsError(real Anthropic body) = true")
	}
}

func TestIsLongContextCreditsError_MatchesUnwrappedMessage(t *testing.T) {
	// Result.Error.Message often unwraps to just the inner message string.
	msg := "Usage credits are required for long context requests."
	if !isLongContextCreditsError(msg) {
		t.Fatalf("expected isLongContextCreditsError(inner message) = true")
	}
}

func TestIsLongContextCreditsError_DoesNotMatchOtherRateLimits(t *testing.T) {
	cases := []string{
		// Generic rate-limit messages that SHOULD NOT trigger the per-request
		// branch — these are per-credential and should still cool the auth.
		`{"type":"error","error":{"type":"rate_limit_error","message":"Number of request tokens has exceeded your per-minute rate limit"}}`,
		"You're out of extra usage. Add more at claude.ai/settings/usage",
		"Too Many Requests",
		`{"type":"error","error":{"type":"rate_limit_error","message":"output tokens per minute exceeded"}}`,
		"",
	}
	for _, c := range cases {
		if isLongContextCreditsError(c) {
			t.Errorf("expected isLongContextCreditsError(%q) = false, got true", c)
		}
	}
}

// statusErrStub satisfies the statusCodeFromError path: it implements
// StatusCode() and Error() so the conductor's status extractor reads 429.
type statusErrStub struct {
	status int
	msg    string
}

func (e *statusErrStub) Error() string   { return e.msg }
func (e *statusErrStub) StatusCode() int { return e.status }

func TestIsRequestInvalidError_LongContext429BailsFast(t *testing.T) {
	err := &statusErrStub{
		status: http.StatusTooManyRequests,
		msg:    `{"type":"error","error":{"type":"rate_limit_error","message":"Usage credits are required for long context requests."}}`,
	}
	if !isRequestInvalidError(err) {
		t.Fatalf("long-context 429 must short-circuit the retry loop (isRequestInvalidError = true)")
	}
}

func TestIsRequestInvalidError_StandardRateLimit429StillRotates(t *testing.T) {
	// Per-credential rate limit should fall through to the rotate path
	// (isRequestInvalidError = false).
	err := &statusErrStub{
		status: http.StatusTooManyRequests,
		msg:    `{"type":"error","error":{"type":"rate_limit_error","message":"output tokens per minute exceeded"}}`,
	}
	if isRequestInvalidError(err) {
		t.Fatalf("standard 429 must NOT short-circuit; expected isRequestInvalidError = false")
	}
}

func TestIsRequestInvalidError_OutOfExtraUsageStillRotates(t *testing.T) {
	// The existing PR #3305 case: 400 "out of extra usage" rotates (returns false).
	err := &statusErrStub{
		status: http.StatusBadRequest,
		msg:    "You're out of extra usage. Add more at claude.ai/settings/usage and keep going.",
	}
	if isRequestInvalidError(err) {
		t.Fatalf("out-of-extra-usage must continue to fall through to rotation; expected false")
	}
}

// Ensure the substring match is stable across known typographic variants in
// case Anthropic ever changes capitalization, punctuation, or wraps it.
func TestIsLongContextCreditsError_StableSubstring(t *testing.T) {
	// All of these include the exact pinned substring.
	for _, msg := range []string{
		"Usage credits are required for long context requests.",
		"  Usage credits are required for long context requests. ",
		`anthropic 429: Usage credits are required for long context.`,
		strings.Repeat("x", 200) + "Usage credits are required for long context" + strings.Repeat("y", 200),
	} {
		if !isLongContextCreditsError(msg) {
			t.Errorf("expected match on %q", msg)
		}
	}
}
