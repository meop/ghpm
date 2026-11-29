package config

type RepoRef struct {
	Owner  string
	Repo   string
	Source string
}

var (
	RepoGh           = RepoRef{Owner: "cli", Repo: "cli", Source: "github.com/cli/cli"}
	RepoGitbin       = RepoRef{Owner: "meop", Repo: "gitbin", Source: "github.com/meop/gitbin"}
	RepoGitbinConfig = RepoRef{Owner: "meop", Repo: "gitbin-config", Source: "github.com/meop/gitbin-config"}
	RepoWedge        = RepoRef{Owner: "meop", Repo: "wedge", Source: "github.com/meop/wedge"}
)
