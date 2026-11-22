package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/brendanstennett/quick-ticket/internal/client"
)

func configCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "config",
		Short: "Map this repo to a project, or show which board and project qt uses here",
		Long: `Repo settings live in the user's qt config, never in the repo. A repo is
identified by its origin (or only) remote, so every clone and worktree shares
them; a repo with no remote is identified by its git directory.`,
		PersistentPreRunE: func(*cobra.Command, []string) error { return nil },
	}
	set := group(&cobra.Command{Use: "set", Short: "Set a repo setting"}, &cobra.Command{
		Use: "project <PREFIX>", Short: "Make PREFIX this repo's default project (for new, claim, ls and watch)", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, a []string) error {
			r, ok := currentRepo()
			if !ok {
				return errors.New("not in a git repository: the mapping is per repo (qt auth login --project sets a global default)")
			}
			t, err := resolveTarget()
			if err != nil {
				return err
			}
			if t.local {
				return fmt.Errorf("a local board ignores the repo's project mapping; it's for the server login (qt --global config set project %s)", a[0])
			}
			p, err := checkProject(t.client(), a[0])
			if err != nil {
				return err
			}
			g, err := loadGlobal()
			if err != nil {
				return err
			}
			id := r.identity()
			if g.Repos == nil {
				g.Repos = map[string]*repoConf{}
			}
			if g.Repos[id] == nil {
				g.Repos[id] = &repoConf{}
			}
			g.Repos[id].Project = p
			if err := saveGlobal(g); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s → project %s\n", id, p)
			return nil
		},
	})
	unset := group(&cobra.Command{Use: "unset", Short: "Remove a repo setting"}, &cobra.Command{
		Use: "project", Short: "Remove this repo's default project", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			r, ok := currentRepo()
			if !ok {
				return errors.New("not in a git repository")
			}
			g, err := loadGlobal()
			if err != nil {
				return err
			}
			id := r.identity()
			if g.Repos[id] == nil || g.Repos[id].Project == "" {
				fmt.Fprintf(cmd.OutOrStdout(), "%s has no project\n", id)
				return nil
			}
			g.Repos[id].Project = ""
			if *g.Repos[id] == (repoConf{}) {
				delete(g.Repos, id)
			}
			if err := saveGlobal(g); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s: project removed\n", id)
			return nil
		},
	})
	return group(cmd, set, unset, configShowCmd())
}

func configShowCmd() *cobra.Command {
	return &cobra.Command{
		Use: "show", Short: "Show the board, project and identity qt resolves to here, and why", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			t, err := resolveTarget()
			if err != nil {
				return err
			}
			if t.repo == "" {
				if r, ok := currentRepo(); ok {
					t.repo = r.identity()
				}
			}
			rows := t.describe()
			if asJSON {
				m := map[string]string{}
				for _, r := range rows {
					m[r[0]] = r[1]
				}
				b, _ := json.Marshal(m)
				fmt.Fprintln(cmd.OutOrStdout(), string(b))
				return nil
			}
			tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
			for _, r := range rows {
				fmt.Fprintf(tw, "%s\t%s\n", r[0], r[1])
			}
			return tw.Flush()
		},
	}
}

// describe is qt config show's rows: key, value.
func (t *target) describe() [][2]string {
	var rows [][2]string
	add := func(k, v string) {
		if v != "" {
			rows = append(rows, [2]string{k, v})
		}
	}
	if t.local {
		add("board", t.db)
		add("socket", sockPath(t.db))
		add("as", t.as)
	} else {
		add("board", t.url)
		add("token", client.MaskToken(t.token))
	}
	add("via", t.via)
	project := t.project
	if project != "" {
		project += " (" + t.projectFrom + ")"
	} else {
		project = "none (every project)"
	}
	add("project", project)
	add("repo", strings.TrimSpace(t.repo))
	return rows
}
