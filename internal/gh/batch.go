package gh

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/meop/gitbin/internal/config"
	"github.com/meop/gitbin/internal/ghapi"
	"github.com/meop/gitbin/internal/httpc"
	"github.com/meop/gitbin/internal/parallel"
	"github.com/meop/gitbin/internal/provider"
)

const batchSize = 50

type graphQLResponse struct {
	Data   map[string]json.RawMessage `json:"data"`
	Errors []struct {
		Message string `json:"message"`
	} `json:"errors"`
}

// errorMessages joins the response's top-level GraphQL errors, if any. GitHub
// answers 200 for a batch even when some of its aliased queries failed (a
// renamed or deleted repo, a scope issue, a rate limit): those failures are
// here, beside the data of the rest.
func (resp graphQLResponse) errorMessages() string {
	msgs := make([]string, 0, len(resp.Errors))
	for _, e := range resp.Errors {
		if e.Message != "" {
			msgs = append(msgs, e.Message)
		}
	}
	return strings.Join(msgs, "; ")
}

type releaseField struct {
	LatestRelease *struct {
		TagName string `json:"tagName"`
	} `json:"latestRelease"`
	VRefs *struct {
		Nodes []struct {
			Name string `json:"name"`
		} `json:"nodes"`
	} `json:"vRefs"`
	NvRefs *struct {
		Nodes []struct {
			Name string `json:"name"`
		} `json:"nodes"`
	} `json:"nvRefs"`
}

// restWorkers bounds the REST update checks made at once
const restWorkers = 5

// BatchLatestVersions finds each item's latest tag. github.com's items go in
// GraphQL batches when there is a token to send them with; every other item,
// GitHub Enterprise hosts' and any with no token, is a REST lookup of its own,
// run through a bounded pool.
func BatchLatestVersions(ctx context.Context, items []BatchItem, cacheTTL string) []BatchResult {
	results := make([]BatchResult, len(items))
	token, _ := ghapi.Token(ghapi.Host)
	var graphQL, rest []int
	for i, item := range items {
		r, err := parseSource(item.Source)
		if err != nil {
			results[i] = BatchResult{Key: item.Key, Err: err}
			continue
		}
		if r.host == ghapi.Host && token != "" {
			graphQL = append(graphQL, i)
		} else {
			rest = append(rest, i)
		}
	}

	for start := 0; start < len(graphQL); start += batchSize {
		idx := graphQL[start:min(start+batchSize, len(graphQL))]
		sub := make([]BatchItem, len(idx))
		for j, i := range idx {
			sub[j] = items[i]
		}
		for j, r := range executeBatch(ctx, sub, cacheTTL) {
			results[idx[j]] = r
		}
	}

	if ttl, err := time.ParseDuration(cacheTTL); err == nil && ttl > 0 {
		ctx = httpc.WithTTL(ctx, ttl)
	}
	tasks := make([]parallel.Task[BatchResult], len(rest))
	for j, i := range rest {
		tasks[j] = parallel.Task[BatchResult]{
			Name: items[i].Key,
			Run:  func() (BatchResult, error) { return restLatest(ctx, items[i]), nil },
		}
	}
	for j, res := range parallel.Run(ctx, tasks, restWorkers) {
		r := res.Value
		if res.Err != nil {
			r = BatchResult{Key: items[rest[j]].Key, Err: res.Err}
		}
		results[rest[j]] = r
	}
	return results
}

// restLatest is one item's latest tag by REST: the latest release's, or for a
// pinned install the newest tag its pin matches.
func restLatest(ctx context.Context, item BatchItem) BatchResult {
	r, err := parseSource(item.Source)
	if err != nil {
		return BatchResult{Key: item.Key, Err: err}
	}
	if item.Pin.Raw == "" {
		var rr restRelease
		if err := r.getJSON(ctx, "releases/latest", &rr); err != nil {
			return BatchResult{Key: item.Key, Err: err}
		}
		return BatchResult{Key: item.Key, LatestTag: rr.TagName}
	}
	tag, err := latestMatchingTag(ctx, r, item.Pin)
	return BatchResult{Key: item.Key, LatestTag: tag, Err: err}
}

func executeBatch(ctx context.Context, items []BatchItem, cacheTTL string) []BatchResult {
	results := make([]BatchResult, len(items))

	aliases := make([]string, len(items))
	ownerMap := make(map[string][2]string)

	for i, item := range items {
		r, err := parseSource(item.Source)
		if err != nil {
			results[i] = BatchResult{Key: item.Key, Err: err}
			continue
		}
		alias := fmt.Sprintf("r%d", i)
		aliases[i] = alias
		ownerMap[alias] = [2]string{r.owner, r.repo}
	}

	query := buildBatchQuery(items, aliases, ownerMap)

	ttl, _ := time.ParseDuration(cacheTTL)
	out, err := ghapi.GraphQL(ctx, query, ttl)
	if err != nil {
		for i := range items {
			if results[i].Err != nil {
				continue
			}
			results[i] = BatchResult{Key: items[i].Key, Err: err}
		}
		return results
	}

	var resp graphQLResponse
	if err := json.Unmarshal(out, &resp); err != nil {
		for i := range items {
			if results[i].Err != nil {
				continue
			}
			results[i] = BatchResult{Key: items[i].Key, Err: fmt.Errorf("parsing batch response: %w", err)}
		}
		return results
	}

	for i, item := range items {
		if results[i].Err != nil {
			continue
		}
		alias := aliases[i]
		raw, ok := resp.Data[alias]
		if !ok {
			if msg := resp.errorMessages(); msg != "" {
				results[i] = BatchResult{Key: item.Key, Err: fmt.Errorf("%s", msg)}
			} else {
				results[i] = BatchResult{Key: item.Key, Err: fmt.Errorf("no data for %s in batch response", item.Key)}
			}
			continue
		}
		var rf releaseField
		if err := json.Unmarshal(raw, &rf); err != nil {
			results[i] = BatchResult{Key: item.Key, Err: fmt.Errorf("parsing release data for %s: %w", item.Key, err)}
			continue
		}

		tag, err := extractTag(rf, item.Pin)
		if err != nil {
			results[i] = BatchResult{Key: item.Key, Err: err}
			continue
		}
		results[i] = BatchResult{Key: item.Key, LatestTag: tag}
	}

	return results
}

func buildBatchQuery(items []BatchItem, aliases []string, ownerMap map[string][2]string) string {
	var b strings.Builder
	b.WriteString("{\n")
	for i, item := range items {
		if aliases[i] == "" {
			continue
		}
		pair := ownerMap[aliases[i]]
		fmt.Fprintf(&b, "  %s: repository(owner: %q, name: %q) {\n", aliases[i], pair[0], pair[1])
		if item.Pin.Raw != "" {
			vq, nvq := tagQueries(item.Pin)
			b.WriteString("    latestRelease { tagName }\n")
			fmt.Fprintf(&b, "    vRefs: refs(refPrefix: \"refs/tags/\", query: %q, orderBy: {field: TAG_COMMIT_DATE, direction: DESC}, first: 100) { nodes { name } }\n", vq)
			fmt.Fprintf(&b, "    nvRefs: refs(refPrefix: \"refs/tags/\", query: %q, orderBy: {field: TAG_COMMIT_DATE, direction: DESC}, first: 100) { nodes { name } }\n", nvq)
		} else {
			b.WriteString("    latestRelease { tagName }\n")
		}
		b.WriteString("  }\n")
	}
	b.WriteString("}")
	return b.String()
}

// tagQueries are the tag name filters for a constraint, v-prefixed and not. GitHub takes a refPrefix only as a whole
// ref namespace ("refs/tags/"), so the version goes in the name query, and extractTag keeps what the pin matches.
func tagQueries(c config.Constraint) (vQuery, nvQuery string) {
	var base string
	if c.Level == config.PinMinor {
		base = fmt.Sprintf("%d.%d.", c.Major, c.Minor)
	} else {
		base = fmt.Sprintf("%d.", c.Major)
	}
	return "v" + base, base
}

func extractTag(rf releaseField, pin config.Constraint) (string, error) {
	if pin.Raw == "" {
		if rf.LatestRelease == nil {
			return "", fmt.Errorf("no latest release returned")
		}
		return rf.LatestRelease.TagName, nil
	}

	var candidates []string
	if rf.VRefs != nil {
		for _, n := range rf.VRefs.Nodes {
			candidates = append(candidates, n.Name)
		}
	}
	if rf.NvRefs != nil {
		for _, n := range rf.NvRefs.Nodes {
			candidates = append(candidates, n.Name)
		}
	}
	best := func(keep func(string) bool) string {
		bestTag := ""
		for _, tag := range candidates {
			if isPrereleaseName(tag) || !config.Matches(pin, tag) || !keep(tag) {
				continue
			}
			if bestTag == "" || config.CompareVersions(tag, bestTag) > 0 {
				bestTag = tag
			}
		}
		return bestTag
	}
	// where two tags carry the version, as a fork's own beside its upstream's can, the prefix of the latest
	// release wins, as it does for an exact pin
	if rf.LatestRelease != nil {
		latest := tagPrefix(rf.LatestRelease.TagName)
		if tag := best(func(t string) bool { return tagPrefix(t) == latest }); tag != "" {
			return tag, nil
		}
	}
	if tag := best(func(string) bool { return true }); tag != "" {
		return tag, nil
	}
	return "", fmt.Errorf("no release found matching %q", pin.Raw)
}

func tagPrefix(tag string) string { return provider.TagPrefix(tag) }

// isPrereleaseName reports whether a tag names a pre-release (v1.0.0-rc.1), whether or not GitHub flags it as one.
func isPrereleaseName(tag string) bool { return config.IsPrerelease(tag) }
