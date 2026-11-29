package cli

import (
	"cmp"
	"context"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/meop/ghpm/internal/config"
	"github.com/meop/ghpm/internal/resolve"
)

func newFindCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "find [term...]",
		Aliases: []string{"f", "fi", "se", "search"},
		Short:   "List cached repos by name, alias, source or description; look an org/project up on the hosts",
		RunE:    runFind,
	}
	addNameFormatFlags(cmd)
	return cmd
}

type repoMatch struct {
	name    string
	aliases []string
	source  string
	descr   string
}

func newRepoMatch(name string, entry config.RepoEntry) repoMatch {
	return repoMatch{name: name, aliases: entry.Aliases, source: entry.URI, descr: entry.Descr}
}

// repoFound is find's question, and the widest ghpm asks: the term starts a
// word of the entry's name, of an alias, of its owner/repo, or of its
// description (config.WordStartsWith). find is where a half remembered name —
// or only what the tool does, or whose it is — becomes the name to type, so it
// reads everything the registry says about an entry. The commands that act
// never do: they take a name or an alias whole.
func repoFound(name string, entry config.RepoEntry, term string) bool {
	if config.WordStartsWith(name, term) ||
		config.WordStartsWith(strings.TrimPrefix(entry.URI, "github.com/"), term) ||
		config.WordStartsWith(entry.Descr, term) {
		return true
	}
	return slices.ContainsFunc(entry.Aliases, func(alias string) bool {
		return config.WordStartsWith(alias, term)
	})
}

func runFind(cmd *cobra.Command, args []string) error {
	ctx := context.Background()
	if cmd != nil && cmd.Context() != nil {
		ctx = cmd.Context()
	}
	// a slashed name is looked up on the hosts, which takes a token
	onHosts := slices.ContainsFunc(args, func(a string) bool { return strings.Contains(a, "/") })
	ci, err := initCommand(ctx, cmdOptions{Manifest: true, Repos: true, GH: onHosts})
	if err != nil {
		return err
	}
	repos := ci.repos
	if len(repos) == 0 && !onHosts {
		print("no repos cached")
		return nil
	}

	if len(args) == 0 {
		var all []repoMatch
		for name, entry := range repos {
			all = append(all, newRepoMatch(name, entry))
		}
		slices.SortFunc(all, func(a, b repoMatch) int {
			return cmp.Compare(a.name, b.name)
		})
		names := make([]string, len(all))
		for i, m := range all {
			names[i] = m.name
		}
		if printNameList(names) {
			return nil
		}
		printMatchTable(all)
		return nil
	}

	for _, term := range args {
		sep()
		if len(args) > 1 {
			print("find: %s", term)
		}

		if strings.Contains(term, "/") {
			findPath(ctx, ci, term)
			continue
		}

		var matches []repoMatch
		for name, entry := range repos {
			if repoFound(name, entry, term) {
				matches = append(matches, newRepoMatch(name, entry))
			}
		}

		if len(matches) == 0 {
			print("no repos matching %q, name it as org/project to look on the hosts", term)
			continue
		}

		slices.SortFunc(matches, func(a, b repoMatch) int {
			return cmp.Compare(a.name, b.name)
		})

		names := make([]string, len(matches))
		for i, m := range matches {
			names[i] = m.name
		}
		if printNameList(names) {
			continue
		}
		printMatchTable(matches)
	}
	return nil
}

// findPath is find for a slashed name, by the rules add resolves it with, and
// listing instead of acting. The registry's matches are the answer when it has
// any; otherwise every known host's is, as found, absent or failed, and nothing
// is picked between them.
func findPath(ctx context.Context, ci *cmdInit, term string) {
	out, err := ci.resolver.Find(ctx, term)
	if err != nil {
		printFail(nil, "%s: %v", term, err)
		return
	}
	if len(out.Results) == 0 {
		var matches []repoMatch
		for _, m := range out.Matches {
			matches = append(matches, newRepoMatch(m.Name, ci.repos[m.Name]))
		}
		if len(matches) == 0 {
			print("%s", noMatch(term, out))
			return
		}
		names := make([]string, len(matches))
		for i, m := range matches {
			names[i] = m.name
		}
		if !printNameList(names) {
			printMatchTable(matches)
		}
		return
	}
	var names []string
	rows := make([][]string, len(out.Results))
	for i, r := range out.Results {
		result := r.Status.String()
		switch r.Status {
		case resolve.Found:
			result += " " + config.NormalizeVersion(r.Release.TagName)
			names = append(names, r.Source)
		case resolve.Failed:
			result += ": " + r.Err.Error()
		}
		rows[i] = []string{r.Host, r.Source, result}
	}
	if printNameList(names) {
		return
	}
	if out.Note != "" {
		print("%s", out.Note)
	}
	printTable([]string{"host", "uri", "result"}, rows, nil)
}

// printMatchTable renders the repo table, dropping the aliases and descr
// columns entirely when no matched entry has one, rather than print a column of
// blanks.
func printMatchTable(matches []repoMatch) {
	withAliases := slices.ContainsFunc(matches, func(m repoMatch) bool { return len(m.aliases) > 0 })
	withDescr := slices.ContainsFunc(matches, func(m repoMatch) bool { return m.descr != "" })
	headers := []string{"name"}
	if withAliases {
		headers = append(headers, "aliases")
	}
	headers = append(headers, "uri")
	if withDescr {
		headers = append(headers, "descr")
	}
	rows := make([][]string, len(matches))
	for i, m := range matches {
		rows[i] = []string{m.name}
		if withAliases {
			rows[i] = append(rows[i], strings.Join(m.aliases, ", "))
		}
		rows[i] = append(rows[i], m.source)
		if withDescr {
			rows[i] = append(rows[i], m.descr)
		}
	}
	printTable(headers, rows, nil)
}
