package httpc_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/meop/gitbin/internal/httpc"
)

func TestResetTime(t *testing.T) {
	now := time.Unix(1_000_000, 0)
	cases := []struct {
		name string
		h    http.Header
		want time.Time
	}{
		{"github", http.Header{"X-Ratelimit-Reset": {"1000300"}}, time.Unix(1_000_300, 0)},
		{"gitlab", http.Header{"Ratelimit-Reset": {"1000400"}}, time.Unix(1_000_400, 0)},
		{"retry-after seconds", http.Header{"Retry-After": {"60"}}, now.Add(time.Minute)},
		{"retry-after wins", http.Header{"Retry-After": {"60"}, "Ratelimit-Reset": {"1000400"}}, now.Add(time.Minute)},
		{"none", http.Header{}, time.Time{}},
	}
	for _, c := range cases {
		if got := httpc.ResetTime(c.h, now); !got.Equal(c.want) {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

func TestStatusError(t *testing.T) {
	reset := time.Now().Add(time.Hour)
	h := http.Header{"Ratelimit-Reset": {strconv.FormatInt(reset.Unix(), 10)}}
	err := httpc.StatusError("gitlab.com", false, 429, h, "/x", "")
	var rl *httpc.RateLimitError
	if !errors.As(err, &rl) || !errors.Is(err, httpc.ErrRateLimited) || rl.Reset.Unix() != reset.Unix() {
		t.Fatalf("%v", err)
	}
	if !strings.Contains(err.Error(), "gitbin auth login gitlab.com") {
		t.Errorf("an anonymous host is told of a token: %v", err)
	}
	if err := httpc.StatusError("gitlab.com", true, 429, h, "/x", ""); strings.Contains(err.Error(), "auth login") {
		t.Errorf("a host that had a token is not: %v", err)
	}
	if err := httpc.StatusError("h", false, 403, http.Header{}, "/x", "Forbidden"); errors.Is(err, httpc.ErrRateLimited) {
		t.Errorf("a plain 403 is no rate limit: %v", err)
	}
	if err := httpc.StatusError("h", false, 403, http.Header{"X-Ratelimit-Remaining": {"0"}}, "/x", "Forbidden"); !errors.Is(err, httpc.ErrRateLimited) {
		t.Errorf("an exhausted 403 is: %v", err)
	}
	if err := httpc.StatusError("h", true, 401, nil, "/x", "bad"); !errors.Is(err, httpc.ErrAuthFailed) {
		t.Errorf("%v", err)
	}
	if err := httpc.StatusError("h", true, 404, nil, "/x", ""); !errors.Is(err, httpc.ErrNotFound) {
		t.Errorf("%v", err)
	}
}

func client(authority, tok, cache string) *http.Client {
	return &http.Client{
		Transport:     httpc.NewTransport(httpc.Options{Host: "h", Authority: authority, Token: tok, CacheDir: cache}),
		CheckRedirect: httpc.CheckRedirect,
	}
}

// a token is sent as a Bearer to its authority alone, whatever a request already carries
func TestTransport_TokenOnlyToItsAuthority(t *testing.T) {
	var got []string
	record := func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.Host+" "+r.Header.Get("Authorization"))
	}
	a := httptest.NewServer(http.HandlerFunc(record))
	b := httptest.NewServer(http.HandlerFunc(record))
	defer a.Close()
	defer b.Close()
	c := client(strings.TrimPrefix(a.URL, "http://"), "tok", "")

	for _, u := range []string{a.URL, b.URL} {
		req, _ := http.NewRequest(http.MethodGet, u, nil)
		req.Header.Set("Authorization", "token stand-in")
		resp, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
	}
	want := []string{strings.TrimPrefix(a.URL, "http://") + " Bearer tok", strings.TrimPrefix(b.URL, "http://") + " "}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("%q, want %q", got, want)
	}
}

// a redirect to another host is followed with no token, and one from https to http is refused
func TestTransport_RedirectsKeepTheTokenHome(t *testing.T) {
	var seen []string
	b := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Header.Get("Authorization"))
	}))
	defer b.Close()
	a := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, b.URL, http.StatusFound)
	}))
	defer a.Close()
	resp, err := client(strings.TrimPrefix(a.URL, "http://"), "tok", "").Get(a.URL)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if len(seen) != 1 || seen[0] != "" {
		t.Errorf("the other host was sent %q", seen)
	}

	req, _ := http.NewRequest(http.MethodGet, "http://x.example/", nil)
	via, _ := http.NewRequest(http.MethodGet, "https://x.example/", nil)
	if err := httpc.CheckRedirect(req, []*http.Request{via}); err == nil {
		t.Error("a downgrade to http was followed")
	}
}

func TestTransport_ConditionalAndTTL(t *testing.T) {
	var hits, conditional int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		if r.Header.Get("Accept") == "application/octet-stream" {
			w.Header().Set("ETag", `"bin"`)
			_, _ = w.Write([]byte("binary"))
			return
		}
		if r.Header.Get("If-None-Match") == `"v1"` {
			conditional++
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", `"v1"`)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"a":1}`))
	}))
	defer srv.Close()
	cache := t.TempDir()
	c := client(strings.TrimPrefix(srv.URL, "http://"), "", cache)
	get := func(accept string, ttl time.Duration) string {
		req, _ := http.NewRequest(http.MethodGet, srv.URL+"/x", nil)
		if accept != "" {
			req.Header.Set("Accept", accept)
		}
		req = req.WithContext(httpc.WithTTL(req.Context(), ttl))
		resp, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		var sb strings.Builder
		buf := make([]byte, 64)
		for {
			n, err := resp.Body.Read(buf)
			sb.Write(buf[:n])
			if err != nil {
				break
			}
		}
		return resp.Header.Get("Content-Type") + " " + sb.String()
	}
	for range 2 {
		if got := get("", 0); got != `application/json {"a":1}` {
			t.Errorf("%q", got)
		}
	}
	if hits != 2 || conditional != 1 {
		t.Errorf("%d requests, %d conditional: the second asks If-None-Match", hits, conditional)
	}
	if got := get("", time.Hour); got != `application/json {"a":1}` || hits != 2 {
		t.Errorf("a fresh answer is used without asking: %q, %d requests", got, hits)
	}
	// a download is never kept
	get("application/octet-stream", 0)
	get("application/octet-stream", 0)
	if hits != 4 || conditional != 1 {
		t.Errorf("%d requests, %d conditional", hits, conditional)
	}
}

func TestTransport_RateLimitStopsTheHost(t *testing.T) {
	var hits int
	reset := time.Now().Add(time.Hour)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		w.Header().Set("X-RateLimit-Remaining", "0")
		w.Header().Set("X-RateLimit-Reset", strconv.FormatInt(reset.Unix(), 10))
		_, _ = w.Write([]byte("ok, but the last one"))
	}))
	defer srv.Close()
	c := client(strings.TrimPrefix(srv.URL, "http://"), "tok", t.TempDir())
	resp, err := c.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	_, err = c.Get(srv.URL)
	var rl *httpc.RateLimitError
	if !errors.As(err, &rl) || hits != 1 || rl.Reset.Unix() != reset.Unix() || !rl.Token {
		t.Errorf("%v after %d requests", err, hits)
	}
}
