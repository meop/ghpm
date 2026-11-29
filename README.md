# ghpm

A package manager that installs portable apps from GitHub Releases, through GitHub's API with a token of its own.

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

After installing, add `~/.ghpm/bin` to your PATH, and give ghpm a GitHub token:

```sh
ghpm auth login           # paste a fine-grained PAT; Contents: Read-only on public repos is enough
```

ghpm uses `GH_TOKEN`, then `GITHUB_TOKEN`, then the token `ghpm auth login` keeps in `~/.ghpm/token` (readable by you
alone). It never reads gh's login. Without a token, a command that needs one asks for it at a terminal.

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
ghpm find fzf             # search cached repos by name, alias, source or description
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
ghpm pull                 # pull repo sources, and ghpm's own wedge, to their latest
ghpm auth login           # keep a GitHub token for ghpm (--with-token reads it from stdin)
ghpm auth status          # which token ghpm uses, and whose it is
ghpm auth logout          # remove the kept token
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
repo_sources = ["github.com/meop/ghpm-config"]
skip_hash_check = false

[color]
fail = "red"
info = "blue"
new = "cyan"
old = "magenta"
pass = "green"
warn = "yellow"
```

| Field             | Default                           | Description                                                                            |
| ----------------- | --------------------------------- | -------------------------------------------------------------------------------------- |
| `cache_ttl`       | `"5m"`                            | How long cached version data stays fresh before re-fetching                            |
| `color`           | see above                         | Output colors by message type                                                          |
| `no_color`        | `false`                           | Disable colored output                                                                 |
| `num_parallel`    | `5`                               | Max concurrent downloads                                                               |
| `repo_sources`    | `["github.com/meop/ghpm-config"]` | Remote sources `ghpm pull` fetches `repo.toml` files from                              |
| `skip_hash_check` | `false`                           | Permanently skip SHA256 hash verification (same as always passing `--skip-hash-check`) |

### Repo map

Package names like `fzf` are resolved to sources via `~/.ghpm/repo/`. Any `repo.toml` file anywhere in that directory
tree contributes to the map — files are merged alphabetically by path, with later files taking precedence on conflicts.
Invalid TOML is a fatal error. Each file is one section per package:

```toml
[rg]
uri = "github.com/BurntSushi/ripgrep"
descr = "Recursively search directories with regex, respecting gitignore."
aliases = ["ripgrep"]
```

`uri` is the package's source: a host and a path, as in `github.com/owner/repo`. `descr` is optional — one sentence
about the tool, shown as a column by `ghpm find` and under the header by `ghpm info`. `aliases` is optional too — other
names the tool is commonly called, accepted wherever the key is: `ghpm add ripgrep` installs `rg`. The package is always
installed, listed and shimmed under its key. The older flat form (`fzf = "github.com/junegunn/fzf"`) is still read, so
an existing personal `repo.toml` keeps working as is.

### How names are matched

A command that acts takes a name whole. `add`, `remove`, `sync` and `info` accept a package's key or one of its aliases,
exactly as spelled (case aside) — `rip` is not `ripgrep`, and a shorter spelling you want is another alias in your own
`repo.toml`.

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
  part that is not a host ghpm knows but has a dot in it is probed, anonymously, to see if a GitHub Enterprise or GitLab
  server answers there; if one does it is a host, and if not the name is read as `org/project`. A host with a port is
  not supported.
- **`org/project`** (`junegunn/fzf`) is first matched against the registry's sources, and when none has that path, asked
  of every known host, with a release your request (a pin included) matches. The known hosts are `github.com`,
  `gitlab.com` and then any others ghpm has been told of or has installed from, by name. One match goes straight to the
  usual confirmation. Several are a numbered pick in that order, and `-y` takes the first, except when a host ahead of
  it did not answer (a rate limit, a network or server error): then ghpm cannot know which row it would have taken, and
  skips the name. A host that failed is reported as failed, never as not having the project. A name nothing has is
  skipped and the rest go on.

GitLab hosts are recognised but not yet installable. ghpm sends its token to `github.com` only; GitHub Enterprise hosts
are asked without one. Once something is installed from a host that was probed, its provider is kept in the manifest, so
the next run does not probe it again; a probe made by `find`, or for a host nothing is installed from, is forgotten.
`ghpm tidy` drops a kept host no installed package is on.

`ghpm pull` fetches `repo.toml` files from | | `skip_hash_check` | `false` | Permanently skip SHA256 hash verification
(same as always passing `--skip-hash-check`) |

### Repo map

Package names like `fzf` are resolved to sources via `~/.ghpm/repo/`. Any `repo.toml` file anywhere in that directory
tree contributes to the map — files are merged alphabetically by path, with later files taking precedence on conflicts.
Invalid TOML is a fatal error. Each file is one section per package:

```toml
[rg]
uri = "github.com/BurntSushi/ripgrep"
descr = "Recursively search directories with regex, respecting gitignore."
aliases = ["ripgrep"]
```

`uri` is the package's source: a host and a path, as in `github.com/owner/repo`. `descr` is optional — one sentence
about the tool, shown as a column by `ghpm find` and under the header by `ghpm info`. `aliases` is optional too — other
names the tool is commonly called, accepted wherever the key is: `ghpm add ripgrep` installs `rg`. The package is always
installed, listed and shimmed under its key. The older flat form (`fzf = "github.com/junegunn/fzf"`) is still read, so
an existing personal `repo.toml` keeps working as is.

### How names are matched

A command that acts takes a name whole. `add`, `remove`, `sync` and `info` accept a package's key or one of its aliases,
exactly as spelled (case aside) — `rip` is not `ripgrep`, and a shorter spelling you want is another alias in your own
`repo.toml`.

A command that reads takes the start of a word. `find`, `list` and `outdated` match a term against the beginning of any
word, a word being whatever sits between characters that are not letters or digits: `go` finds `golangci-lint` and
`go-task`, and never `cargo`. `list` and `outdated` look at installed names and their aliases; `find` also looks at each
entry's `owner/repo` and `descr`. Look with `find`, then act with the name it shows.

GitHub itself is only searched as a fallback, and held to the same two rules. For a name the registry does not have,
`add` and `info` offer the GitHub repos named exactly that, whoever owns them, and you pick one: `ghpm add fzf` would
offer `junegunn/fzf` and never `junegunn/fzf.vim`. For a term that found nothing, `find` offers to search GitHub, and
lists the repos whose name or description has a word starting with it. So a vague term goes to `find` first; `add` will
not guess from it.

`ghpm pull` fetches `repo.toml` files from the sources in `repo_sources` and writes them into `~/.ghpm/repo/`, each only
when GitHub's copy differs from the one there. You can also place your own `repo.toml` files there in any layout —
`~/.ghpm/repo/` is never touched by `ghpm tidy` and is managed manually (or via `ghpm pull`).

`ghpm pull` also moves the tool ghpm uses itself, kept under `~/.ghpm/vendor/`, to its latest release:
[wedge](https://github.com/meop/wedge), whose `mallet` stamps its shims. It says what it checked and what changed. No
other command looks for a newer one: each uses what is there, and only fetches one where there is none, as on a new
machine. A release is checked before it is used: its archive against the release's checksums, and those checksums
against their signature by the meop release key. Shims keep the wedge they were stamped with until `ghpm sync
--reinstall` restamps them. `ghpm upgrade` checks ghpm's own release the same way.

## Behavior

- Each downloaded asset's SHA256 is checked against the digest GitHub reports; a mismatch fails the install (bypass with
  `--skip-hash-check`)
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
