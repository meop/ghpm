package fakegh

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
)

// Probe stands in for the hosts a provider probe asks, as the Transport of an
// http.Client a test installs as the probe's. A host it was not told of does
// not answer at all, as a host that is down or does not exist does not.
type Probe struct {
	mu    sync.Mutex
	hosts map[string]*probeHost
	calls []string
}

type probeHost struct {
	gitlab, ghe map[string]bool
	status      int
}

// NewProbe is a Probe that knows no host.
func NewProbe() *Probe { return &Probe{hosts: map[string]*probeHost{}} }

func (p *Probe) host(name string) *probeHost {
	p.mu.Lock()
	defer p.mu.Unlock()
	h, ok := p.hosts[name]
	if !ok {
		h = &probeHost{gitlab: map[string]bool{}, ghe: map[string]bool{}}
		p.hosts[name] = h
	}
	return h
}

// GitLab makes host answer as a GitLab instance with these projects: the
// others it answers 404.
func (p *Probe) GitLab(host string, projects ...string) {
	h := p.host(host)
	for _, pr := range projects {
		h.gitlab[pr] = true
	}
}

// GHE makes host answer as a GitHub Enterprise server with these repos.
func (p *Probe) GHE(host string, repos ...string) {
	h := p.host(host)
	for _, r := range repos {
		h.ghe[r] = true
	}
}

// Up makes host answer, 404 to everything: a host neither provider is on.
func (p *Probe) Up(host string) { p.host(host) }

// Status makes host answer every request with this status, as a server
// failing or rate limiting does.
func (p *Probe) Status(host string, code int) { p.host(host).status = code }

// Calls are the requests made so far, as "host /path".
func (p *Probe) Calls() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.calls...)
}

// Client is an HTTP client that asks this Probe.
func (p *Probe) Client() *http.Client { return &http.Client{Transport: p} }

// RoundTrip answers as the host asked would.
func (p *Probe) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Header.Get("Authorization") != "" {
		return nil, fmt.Errorf("probe sent a token to %s", req.URL.Host)
	}
	p.mu.Lock()
	p.calls = append(p.calls, req.URL.Host+" "+req.URL.EscapedPath())
	h, ok := p.hosts[req.URL.Host]
	p.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("dial tcp: lookup %s: no such host", req.URL.Host)
	}
	if h.status != 0 {
		return reply(req, h.status, `{"message":"unavailable"}`), nil
	}
	path := req.URL.EscapedPath()
	switch {
	case strings.HasPrefix(path, "/api/v4/projects/"):
		name, _ := url.PathUnescape(strings.TrimPrefix(path, "/api/v4/projects/"))
		if h.gitlab[name] {
			return reply(req, 200, fmt.Sprintf(`{"id":1,"path_with_namespace":%q}`, name)), nil
		}
	case strings.HasPrefix(path, "/api/v3/repos/"):
		name := strings.TrimPrefix(path, "/api/v3/repos/")
		if h.ghe[name] {
			return reply(req, 200, fmt.Sprintf(`{"id":1,"full_name":%q}`, name)), nil
		}
	}
	return reply(req, 404, `{"message":"Not Found"}`), nil
}

func reply(req *http.Request, code int, body string) *http.Response {
	return &http.Response{
		StatusCode: code,
		Status:     http.StatusText(code),
		Header:     http.Header{"Content-Type": {"application/json"}},
		Body:       io.NopCloser(bytes.NewBufferString(body)),
		Request:    req,
	}
}
