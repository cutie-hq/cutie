package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/brendanstennett/quick-ticket/internal/skills"
	embedded "github.com/brendanstennett/quick-ticket/skills"
)

// skillTarget resolves where skills are (or will be) installed.
type skillTarget struct {
	user bool
	dir  string
}

func (t *skillTarget) flags(cmd *cobra.Command) {
	cmd.Flags().Bool("project", false, "the project's .claude/skills (default; git root, else the current directory)")
	cmd.Flags().BoolVar(&t.user, "user", false, "~/.claude/skills")
	cmd.Flags().StringVar(&t.dir, "dir", "", "install into this skills directory instead")
	cmd.MarkFlagsMutuallyExclusive("project", "user", "dir")
}

func (t *skillTarget) path() (string, error) {
	switch {
	case t.dir != "":
		return t.dir, nil
	case t.user:
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(home, ".claude", "skills"), nil
	}
	wd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	return filepath.Join(projectRoot(wd), ".claude", "skills"), nil
}

// projectRoot is the nearest ancestor holding .git, else dir itself.
func projectRoot(dir string) string {
	for d := dir; ; {
		if _, err := os.Stat(filepath.Join(d, ".git")); err == nil {
			return d
		}
		parent := filepath.Dir(d)
		if parent == d {
			return dir
		}
		d = parent
	}
}

// skillNames is the given names, or every embedded skill when none are given.
func skillNames(args []string) ([]string, error) {
	if len(args) > 0 {
		for _, n := range args {
			if _, err := skills.Get(embedded.FS, n); err != nil {
				return nil, err
			}
		}
		return args, nil
	}
	list, err := skills.List(embedded.FS)
	if err != nil {
		return nil, err
	}
	names := make([]string, len(list))
	for i, s := range list {
		names[i] = s.Name
	}
	return names, nil
}

func skillCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "skill",
		Short: "Install the agent skills built into qt as editable files",
		Long: `Agent skills ship inside qt and install as files you own: edit them to fit your
team. qt stamps each SKILL.md with a content hash, so it can tell your edits
from upstream changes and never overwrites an edited skill without --force.

Update flow: qt skill list → qt skill diff → merge by hand, or install --force.`,
		// Purely local: no server config needed.
		PersistentPreRunE: func(*cobra.Command, []string) error { return nil },
	}
	cmd.AddCommand(skillListCmd(), skillShowCmd(), skillInstallCmd(), skillDiffCmd())
	return cmd
}

func skillListCmd() *cobra.Command {
	var t skillTarget
	cmd := &cobra.Command{Use: "list", Short: "List built-in skills and whether they're installed, modified or outdated", Args: cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			dir, err := t.path()
			if err != nil {
				return err
			}
			list, err := skills.List(embedded.FS)
			if err != nil {
				return err
			}
			type row struct {
				skills.Skill
				skills.State
				Status string `json:"status"`
			}
			rows := make([]row, len(list))
			for i, s := range list {
				st, err := skills.Status(embedded.FS, dir, s.Name, version)
				if err != nil {
					return err
				}
				rows[i] = row{s, st, st.String()}
			}
			if asJSON {
				return json.NewEncoder(os.Stdout).Encode(map[string]any{"dir": dir, "skills": rows})
			}
			tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
			fmt.Fprintf(tw, "NAME\tSTATUS\tDESCRIPTION\n")
			for _, r := range rows {
				fmt.Fprintf(tw, "%s\t%s\t%s\n", r.Name, r.Status, truncate(r.Description, 72))
			}
			if err := tw.Flush(); err != nil {
				return err
			}
			fmt.Fprintf(os.Stderr, "(%s)\n", dir)
			return nil
		}}
	t.flags(cmd)
	return cmd
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

func skillShowCmd() *cobra.Command {
	return &cobra.Command{Use: "show <name> [file]", Short: "Print a built-in skill's SKILL.md (or one of its files)", Args: cobra.RangeArgs(1, 2),
		RunE: func(_ *cobra.Command, a []string) error {
			s, err := skills.Get(embedded.FS, a[0])
			if err != nil {
				return err
			}
			file := "SKILL.md"
			if len(a) == 2 {
				file = a[1]
			}
			b, err := fs.ReadFile(embedded.FS, path.Join(s.Name, file))
			if errors.Is(err, fs.ErrNotExist) {
				return fmt.Errorf("%s has no file %q (files: %v)", s.Name, file, s.Files)
			}
			if err != nil {
				return err
			}
			_, err = os.Stdout.Write(b)
			return err
		}}
}

func skillInstallCmd() *cobra.Command {
	var t skillTarget
	var force, merged bool
	cmd := &cobra.Command{Use: "install [name...]", Short: "Install or update skills (all by default); edited skills are skipped without --force",
		RunE: func(_ *cobra.Command, a []string) error {
			dir, err := t.path()
			if err != nil {
				return err
			}
			if merged && len(a) == 0 {
				return errors.New("--merged needs the skill names you merged by hand")
			}
			names, err := skillNames(a)
			if err != nil {
				return err
			}
			if merged {
				for _, n := range names {
					added, err := skills.MarkMerged(embedded.FS, dir, n, version)
					if err != nil {
						return err
					}
					fmt.Printf("%-14s marked merged with %s\n", n, version)
					for _, f := range added {
						fmt.Printf("%-14s   added new upstream file %s\n", "", f)
					}
				}
				return nil
			}
			skipped := 0
			for _, n := range names {
				act, err := skills.Install(embedded.FS, dir, n, version, force)
				if err != nil {
					return err
				}
				line := string(act)
				switch act {
				case skills.Kept:
					line += " (local edits; nothing new upstream)"
				case skills.Newer:
					line += ": installed by a newer qt; left alone (install --force to replace)"
				case skills.Skipped:
					skipped++
					if st, err := skills.Status(embedded.FS, dir, n, version); err == nil && !st.Installed {
						line += ": would overwrite files already in its directory (qt skill diff " + n +
							", then move them or install --force)"
					} else {
						line += ": would overwrite local changes (qt skill diff " + n +
							", merge by hand then install --merged " + n + ", or install --force)"
					}
				}
				fmt.Printf("%-14s %s\n", n, line)
			}
			fmt.Fprintf(os.Stderr, "(%s)\n", dir)
			if skipped > 0 {
				return fmt.Errorf("%d skill(s) skipped", skipped)
			}
			return nil
		}}
	t.flags(cmd)
	cmd.Flags().BoolVar(&force, "force", false, "overwrite skills that have local edits")
	cmd.Flags().BoolVar(&merged, "merged", false, "after merging upstream changes into an edited skill by hand: mark it current, keeping your edits")
	cmd.MarkFlagsMutuallyExclusive("force", "merged")
	return cmd
}

func skillDiffCmd() *cobra.Command {
	var t skillTarget
	cmd := &cobra.Command{Use: "diff [name...]", Short: "Show what install --force would change: installed copy → built-in version",
		RunE: func(_ *cobra.Command, a []string) error {
			dir, err := t.path()
			if err != nil {
				return err
			}
			names, err := skillNames(a)
			if err != nil {
				return err
			}
			for _, n := range names {
				d, err := skills.Diff(embedded.FS, dir, n)
				if err != nil {
					return err
				}
				fmt.Print(d)
			}
			return nil
		}}
	t.flags(cmd)
	return cmd
}
