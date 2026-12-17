package main

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/cutie-hq/cutie/internal/importer"
)

func importCmd() *cobra.Command {
	var project, format string
	var mapStatus, mapUser []string
	var dryRun bool
	cmd := &cobra.Command{Use: "import [file|-] --project <PREFIX>", Short: "Import one project's tickets, keeping their numbers (cutie's JSON lines: qt export's, or your own)",
		Args: cobra.MaximumNArgs(1), RunE: func(_ *cobra.Command, a []string) error {
			if format != "jsonl" {
				return fmt.Errorf("unknown format %q (jsonl)", format)
			}
			statuses, err := pairs("--map-status", mapStatus)
			if err != nil {
				return err
			}
			users, err := pairs("--map-user", mapUser)
			if err != nil {
				return err
			}
			var in io.Reader = os.Stdin
			if len(a) == 1 && a[0] != "-" {
				f, err := os.Open(a[0])
				if err != nil {
					return err
				}
				defer f.Close()
				in = f
			}
			recs, err := importer.FromCutie(in)
			if err != nil {
				return err
			}
			qt := "qt"
			if globalFlag {
				qt = "qt --global"
			}
			r, err := importer.Run(ctx(), importer.ClientDest{C: server()}, recs, importer.Options{
				Source: "cutie", Project: project, MapStatus: statuses, MapUser: users, DryRun: dryRun, Command: qt})
			if err != nil {
				return err
			}
			r.Write(os.Stdout)
			return nil
		}}
	f := cmd.Flags()
	f.StringVar(&project, "project", "", "the destination project's prefix (required); ticket numbers are kept under it")
	f.StringVar(&format, "format", "jsonl", "the source format: jsonl (cutie's JSON lines; see the Import guide)")
	f.StringSliceVar(&mapStatus, "map-status", nil, "source=destination status, repeated or comma separated (default: the same name, else the only status of its category)")
	f.StringSliceVar(&mapUser, "map-user", nil, "source=member to assign, or source=- to leave unassigned (default: the same name, if a member)")
	f.BoolVar(&dryRun, "dry-run", false, "check and print the counts and mappings; write nothing")
	_ = cmd.MarkFlagRequired("project")
	return cmd
}

// pairs parses src=dest flag values.
func pairs(flag string, vals []string) (map[string]string, error) {
	out := map[string]string{}
	for _, v := range vals {
		from, to, ok := strings.Cut(v, "=")
		if from, to = strings.TrimSpace(from), strings.TrimSpace(to); !ok || from == "" || to == "" {
			return nil, fmt.Errorf("%s %q: want source=destination", flag, v)
		}
		if prev, ok := out[from]; ok && prev != to {
			return nil, fmt.Errorf("%s maps %s to both %s and %s", flag, from, prev, to)
		}
		out[from] = to
	}
	return out, nil
}
