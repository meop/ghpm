# ghpm

A package manager that installs portable apps from GitHub and GitLab releases, through each host's API.

## Install

**Linux / macOS:**

```sh
curl --fail-with-body --location --no-progress-meter --url https://raw.githubusercontent.com/meop/ghpm/main/install.sh | sh
```

**Windows:**

```powershell
irm -ErrorAction Stop -Uri https://raw.githubusercontent.com/meop/ghpm/main/install.ps1 | iex
```

**From source:**

```sh
go install github.com/meop/ghpm/cmd/ghpm@latest
```

After installing, add `~/.ghpm/bin` to your PATH. Public releases install with no credentials at all.

A token is optional but lifts a host's rate limits: GitHub allows 60 REST requests an hour from one address without one
and 5,000 with one, and none of its GraphQL; gitlab.com allows about 500 API requests a minute without one and 2,000
with one. When a host turns requests away, ghpm stops work on that host and says when its limit resets.

```sh
ghpm auth login           # keep a github.com token; a fine-grained PAT with Contents: Read-only is enough
ghpm auth login gitlab.com
ghpm auth status          # each host with a token: its provider, where the token is from, and whose it is
```

A host's token is the first of its environment variables that is set, else the file `ghpm auth login <host>` keeps in
`~/.ghpm/token/<host>` (readable by you alone):

| Host                     | Environment                                           |
| ------------------------ | ----------------------------------------------------- |
| `github.com`             | `GH_TOKEN`, then `GITHUB_TOKEN`                       |
| the host `GH_HOST` names | `GH_ENTERPRISE_TOKEN`, then `GITHUB_ENTERPRISE_TOKEN` |
| `gitlab.com`             | `GITLAB_TOKEN`                                        |
| Any other host           | the file only                                         |

The Enterprise variables are for the one host `GH_HOST` names, as gh scopes them: a host a registry or a probe says
speaks GitHub's API is never sent them. A token kept for an older ghpm in a single `~/.ghpm/token` file is not read;
remove it and run `ghpm auth login`.

A token is sent to the host it is for and to no other, as a Bearer token, and is dropped from a download that redirects
elsewhere. ghpm never reads gh's or glab's own login.

## Usage

```sh
ghpm add fzf              # install latest fzf
ghpm add fzf@14           # install latest fzf 14.x (tracks within major)
ghpm add fzf@14.1         # install latest fzf 14.1.x (tracks within minor)
ghpm add fzf@14.1.0       # install exact fzf 14.1.0 (static, never updates)
ghpm add fzf ripgrep bat  # install multiple in parallel
ghpm add junegunn/fzf     # a project the registry does not know, looked up by its exact path on each known host
ghpm add github.com/junegunn/fzf  # ...or named in full, with its host
ghpm add gitlab.example.org/team/sub/tool # a host ghpm does not know is probed for its provider

ghpm list                 # show installed packages
ghpm list fzf rip         # show only packages a term starts a word of
ghpm find fzf             # list registry packages by name, alias, source or description
ghpm find regex           # ...when what you remember is what the tool does
ghpm find junegunn/fzf    # which known hosts have that project, with what release, and which failed to answer
ghpm info fzf             # show available releases and assets
ghpm info fzf@0           # ...and the assets of the newest release a pin allows, as add would pick it
ghpm outdated             # check for updates
ghpm outdated fzf         # check updates for only packages a term starts a word of

ghpm sync                 # update all floating and major/minor-pinned packages
ghpm sync fzf             # update specific package

ghpm renew                # a fresh copy of every package, at the release each already has
ghpm renew fzf            # a fresh copy of specific package

ghpm download fzf         # download release asset to cache without installing
ghpm download fzf@0.60    # ...of the newest release a pin allows, as add would pick it
ghpm download --path /tmp fzf # download release asset to a specific directory

ghpm remove fzf           # remove package
ghpm tidy                 # remove unused cached assets, stale api answers and orphaned package dirs
ghpm tidy --all           # remove all cached assets

ghpm upgrade              # upgrade ghpm itself
ghpm pull                 # pull registry sources, and ghpm's own wedge, to their latest
ghpm auth login [host]    # keep a token for a host, default github.com (read from the terminal, or stdin with --with-token)
ghpm auth status [host]   # each host with a token, or just that host: its provider, where the token is from, whose it is
ghpm auth logout [host]   # remove the token kept for a host
ghpm doctor               # check system health
```

### Global flags

| Flag                | Description                                                                               |
| ------------------- | ----------------------------------------------------------------------------------------- |
| `--dry-run`, `-n`   | Print what would be done without executing                                                |
| `--yes`, `-y`       | Skip confirmation prompts                                                                 |
| `--verbose`, `-v`   | Also print the checks and syncs of ghpm's vendored tools, and more detail on their errors |
| `--non-interactive` | Never prompt; for scripted use                                                            |

### Per-command flags

| Flag                  | Commands                   | Description                                                                    |
| --------------------- | -------------------------- | ------------------------------------------------------------------------------ |
| `--force`, `-f`       | `add`, `sync`, `renew`     | Replace a file in `~/.ghpm/bin` that ghpm did not put there                    |
| `--path`              | `download`                 | Destination directory (default: `~/.ghpm/download/`)                           |
| `--all`               | `tidy`                     | Remove all cached assets regardless of installation status                     |
| `--long-names`, `-l`  | `list`, `find`, `outdated` | Print names only, one per line, and nothing when there are none                |
| `--short-names`, `-s` | `list`, `find`, `outdated` | Print names only, space-separated on one line, and nothing when there are none |
| `--skip-hash-check`   | `add`, `sync`, `download`  | Skip SHA256 hash verification of downloaded assets                             |

### Version pinning

| Syntax       | Meaning        | Updates                                  |
| ------------ | -------------- | ---------------------------------------- |
| `fzf`        | Latest version | Yes — `ghpm sync` fetches newest release |
| `fzf@14`     | Latest 14.x    | Yes — within major only                  |
| `fzf@14.1`   | Latest 14.1.x  | Yes — within major.minor only            |
| `fzf@14.1.0` | Exact version  | Never — static pin                       |

A pinned package keeps the constraint as its name (e.g., `fzf@14`, not `fzf@14.2.1`); `ghpm list` shows the version
installed.

### Portable app support

ghpm finds the binaries in a release's archive on its own, and puts each on your PATH through `~/.ghpm/bin`. GitHub
releases are portable apps, so nothing else needs setting up.

You can select **multiple assets** from a single release, for builds split across assets — e.g. one whose shared
libraries ship in a separate archive that must sit beside the executables. Later selections win where files collide.

### Configuration

`~/.ghpm/config.toml` is **not created by default** — ghpm runs fine without it. Create it to override any of these
defaults:

```toml
cache_ttl = "5m"
no_color = false
num_parallel = 5
registry_sources = ["github.com/meop/ghpm-config"]
skip_hash_check = false

[color]
fail = "red"
info = "blue"
new = "cyan"
old = "magenta"
pass = "green"
warn = "yellow"
```

| Field              | Default                           | Description                                                                            |
| ------------------ | --------------------------------- | -------------------------------------------------------------------------------------- |
| `cache_ttl`        | `"5m"`                            | How long cached version data stays fresh before re-fetching                            |
| `color`            | see above                         | Output colors by message type                                                          |
| `no_color`         | `false`                           | Disable colored output                                                                 |
| `num_parallel`     | `5`                               | Max concurrent downloads                                                               |
| `registry_sources` | `["github.com/meop/ghpm-config"]` | Remote sources `ghpm pull` fetches registry files from                                 |
| `skip_hash_check`  | `false`                           | Permanently skip SHA256 hash verification (same as always passing `--skip-hash-check`) |

### Registry

Package names like `fzf` are resolved to sources through the registry: every `.toml` file anywhere under
`~/.ghpm/registry/`, under any name, merged into one. Invalid TOML, or anything ghpm does not know, is a fatal error. A
file has at most two top-level tables, `pkg` and `host`:

```toml
[pkg.rg]
source = "github.com/BurntSushi/ripgrep"
descr = "Recursively search directories with regex, respecting gitignore."
aliases = ["ripgrep"]

[host."gitlab.gnome.org"]
provider = "gitlab"
```

`source` is required: the package's host and path, as in `github.com/owner/repo`. `descr` is optional — one sentence
about the tool, shown as a column by `ghpm find` and under the header by `ghpm info`. `aliases` is optional too — other
names the tool is commonly called, accepted wherever the key is: `ghpm add ripgrep` installs `rg`. The package is always
installed, listed and shimmed under its key.

`[host."<host>"]` says which provider (`github` or `gitlab`) a host other than `github.com` and `gitlab.com` speaks, for
a host that should not be probed. Hosts are merged across files; if two files give one host different providers, that
host is unusable until the files agree, and using it reports the host, the providers and the files.

Two files may give one package name different sources. A bare name then matches each, and `add` asks for a pick in host
order (`-y` takes the first). The same source given twice is one entry.

`ghpm pull` fetches every `.toml` file at the root of each source in `registry_sources` and writes them into
`~/.ghpm/registry/<source>/`, each only when GitHub's copy differs from the one there, and deletes cached files no
longer upstream. You can also place your own `.toml` files under `~/.ghpm/registry/` in any layout — it is never touched
by `ghpm tidy` and is managed manually (or via `ghpm pull`, which only touches `~/.ghpm/registry/<source>/`).

### How names are matched

A command that acts takes a name whole. `add`, `remove`, `sync` and `info` accept a package's key or one of its aliases,
exactly as spelled (case aside) — `rip` is not `ripgrep`, and a shorter spelling you want is another alias in your own
registry file.

A command that reads takes the start of a word. `find`, `list` and `outdated` match a term against the beginning of any
word, a word being whatever sits between characters that are not letters or digits: `go` finds `golangci-lint` and
`go-task`, and never `cargo`. `list` and `outdated` look at installed names and their aliases; `find` also looks at each
entry's `owner/repo` and `descr`. Look with `find`, then act with the name it shows.

### How a name finds its source

Nothing is searched, and nothing is guessed. ghpm looks a name up in the registry, or asks the hosts for exactly the
path you gave it:

- **A bare name** (`fzf`) is a registry name or alias, or something already installed, and nothing else. It is never
  looked up on a host; for a project the registry does not know, give `org/project`.
- **`host/path`** (`github.com/junegunn/fzf`, `gitlab.com/group/subgroup/project`) is that project on that host. A first
  part that is not a host ghpm knows but has a dot in it is probed (with that host's own kept token, if `ghpm auth
  login` kept one, else anonymously) to see if a GitHub Enterprise or GitLab server answers there; if one does it is a
  host, and if not the name is read as `org/project`. A host with a port is not supported.
- **`org/project`** (`junegunn/fzf`) is first matched against the registry's sources, and when none has that path, asked
  of every known host, with a release your request (a pin included) matches. The known hosts are `github.com`,
  `gitlab.com` and then any others ghpm has been told of or has installed from, by name. One match goes straight to the
  usual confirmation. Several are a numbered pick in that order, and `-y` takes the first, except when a host ahead of
  it did not answer (a rate limit, a network or server error): then ghpm cannot know which row it would have taken, and
  skips the name. A host that failed is reported as failed, never as not having the project. A name nothing has is
  skipped and the rest go on.

GitLab works as GitHub does, on `gitlab.com` and on self-managed hosts, with projects in nested groups. A GitLab release
has no prerelease flag, so a tag that names one (`v1.2.0-rc.1`) is one, and a release dated in the future (an upcoming
release) is never taken for the latest; both can still be asked for by their tag. A release's assets are its links. Once
something is installed from a host that was probed, its provider is kept in the manifest, so the next run does not probe
it again; a probe made by `find`, or for a host nothing is installed from, is forgotten. `ghpm tidy` drops a kept host
no installed package is on, and one the registry now states.

`ghpm pull` also moves the tool ghpm uses itself, kept under `~/.ghpm/vendor/`, to its latest release:
[wedge](https://github.com/meop/wedge), whose `mallet` stamps its shims. It says what it checked and what changed. No
other command looks for a newer one: each uses what is there, and only fetches one where there is none, as on a new
machine. A release is checked before it is used: its archive against the release's checksums, and those checksums
against their signature by the meop release key. Shims keep the wedge they were stamped with until `ghpm sync
--reinstall` restamps them. `ghpm upgrade` checks ghpm's own release the same way.

## Behavior

- Each downloaded asset's SHA256 is checked before it is used, against the digest GitHub reports or, on GitLab, the
  release's checksum list (`checksums.txt`, `SHA256SUMS`: `sha256sum` format); a mismatch fails the install (bypass with
  `--skip-hash-check`). An asset the release gives no checksum for installs unchecked
- A release whose only asset is `nightly-tag.txt` points at another tag of the same project, whose assets it uses; this
  works the same on either host
- `sync` keeps the choices you made at install time — which binaries to add, what to name them — as long as a release
  offers the same binaries and fonts; if that set changes, it asks again from scratch
- A package that fails partway is rolled back to the version you had, so re-running the command simply retries it; other
  packages in the same run are unaffected
- `ghpm upgrade` replaces only the ghpm the install script put in `~/.ghpm/bin`. One installed another way (a package
  manager, `go install`) works the same and keeps the same `~/.ghpm`, but is upgraded by what installed it

## Where packages live

A package is unpacked to `~/.ghpm/extract/<name>/<version>`, and its shims in `~/.ghpm/bin` run it through
`~/.ghpm/extract/<name>/version`, a file naming that version. An update unpacks the new version beside the old, rewrites
that file, and only then removes the old version, so the shims stay the same files from one version to the next, and a
program still running from the old version (the shell you ran `ghpm sync` in, say) keeps running. A version a running
program was started from is kept, on every platform, and `ghpm tidy` removes it once nothing runs from it: a server
outlives the update that replaced it, and macOS's firewall drops connections to a program whose binary is gone.

## Verifying releases

Release archives contain `LICENSE`. Verify the signed checksum manifest with the public release key before checking
downloaded artifacts:

```sh
gpg --verify SHA256SUMS.sig SHA256SUMS
sha256sum --ignore-missing --check SHA256SUMS
```

## License

[MIT](LICENSE)
