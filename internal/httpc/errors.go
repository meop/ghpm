// Package httpc is what gitbin's providers share to talk to a host's API: the
// errors a host's answer means, a transport that sends a host's token to that
// host alone, keeps answers for conditional requests, and stops a host's work
// once it has turned requests away for their number, and the redirect rule that
// keeps a token from following a download elsewhere.
package httpc

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

var (
	ErrRateLimited = errors.New("rate limited")
	ErrAuthFailed  = errors.New("the host turned the token away")
	ErrNotFound    = errors.New("not found")
	// ErrServer is a 5xx: the host failed, and a smaller request may not
	ErrServer = errors.New("server error")
)

// RateLimitError is a host turning requests away for their number. It is what
// every later request to the host answers until Reset, without being sent.
type RateLimitError struct {
	Host string
	// Reset is when the host takes requests again; zero when it did not say.
	Reset time.Time
	// Token is whether a token was sent, which decides whether to suggest one.
	Token bool
}

func (e *RateLimitError) Unwrap() error { return ErrRateLimited }

func (e *RateLimitError) Error() string {
	msg := e.Host + " rate limit reached"
	if e.Reset.IsZero() {
		msg += "; try again later"
	} else {
		wait := max(time.Until(e.Reset).Round(time.Second), 0)
		msg += fmt.Sprintf("; it resets at %s (in %s)", e.Reset.Local().Format("15:04:05 MST"), wait)
	}
	if !e.Token {
		msg += "; a token raises the limit: run `gitbin auth login " + e.Host + "`"
	}
	return msg
}

// ResetTime is when a host's headers say its limit resets: Retry-After
// (seconds or a date), else GitHub's X-RateLimit-Reset or GitLab's
// RateLimit-Reset (Unix seconds). Zero when none is there.
func ResetTime(h http.Header, now time.Time) time.Time {
	if v := strings.TrimSpace(h.Get("Retry-After")); v != "" {
		if secs, err := strconv.Atoi(v); err == nil {
			return now.Add(time.Duration(secs) * time.Second)
		}
		if t, err := http.ParseTime(v); err == nil {
			return t
		}
	}
	for _, name := range []string{"X-RateLimit-Reset", "RateLimit-Reset"} {
		if secs, err := strconv.ParseInt(strings.TrimSpace(h.Get(name)), 10, 64); err == nil && secs > 0 {
			return time.Unix(secs, 0)
		}
	}
	return time.Time{}
}

// Exhausted says whether h reports no requests left in the window.
func Exhausted(h http.Header) bool {
	return h.Get("X-RateLimit-Remaining") == "0" || h.Get("RateLimit-Remaining") == "0"
}

// Limited says whether a response is a host turning requests away for their
// number: a 429, or a 403 that says so.
func Limited(code int, h http.Header, text string) bool {
	switch code {
	case http.StatusTooManyRequests:
		return true
	case http.StatusForbidden:
		return Exhausted(h) || h.Get("Retry-After") != "" || strings.Contains(strings.ToLower(text), "rate limit")
	}
	return false
}

// StatusError says what a failed response means: by its status, and the
// host's message for it. token is whether one was sent.
func StatusError(host string, token bool, code int, h http.Header, path, message string) error {
	if message == "" {
		message = http.StatusText(code)
	}
	what := fmt.Sprintf("HTTP %d: %s (%s)", code, message, path)
	switch {
	case Limited(code, h, message):
		return &RateLimitError{Host: host, Reset: ResetTime(h, time.Now()), Token: token}
	case code == http.StatusUnauthorized:
		return fmt.Errorf("%w: %s", ErrAuthFailed, what)
	case code == http.StatusNotFound:
		return fmt.Errorf("%w: %s", ErrNotFound, what)
	case code >= 500:
		return fmt.Errorf("%w: %s", ErrServer, what)
	}
	return errors.New(what)
}
