package config

type RepoRef struct {
	Owner  string
	Repo   string
	Source string
}

var (
	RepoGh         = RepoRef{Owner: "cli", Repo: "cli", Source: "github.com/cli/cli"}
	RepoGhpm       = RepoRef{Owner: "meop", Repo: "ghpm", Source: "github.com/meop/ghpm"}
	RepoGhpmConfig = RepoRef{Owner: "meop", Repo: "ghpm-config", Source: "github.com/meop/ghpm-config"}
	RepoWedge      = RepoRef{Owner: "meop", Repo: "wedge", Source: "github.com/meop/wedge"}
)
