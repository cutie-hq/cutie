package main

import (
	"net/url"

	"github.com/spf13/cobra"
)

func exportCmd() *cobra.Command {
	var project, format, outPath string
	var statuses []string
	cmd := &cobra.Command{Use: "export", Short: "Export tickets as JSON lines (lossless) or CSV, to stdout or -o",
		Args: cobra.NoArgs, RunE: func(*cobra.Command, []string) error {
			v := url.Values{}
			if project != "" {
				v.Set("project", project)
			}
			for _, s := range statuses {
				v.Add("status", s)
			}
			if format != "" {
				v.Set("format", format)
			}
			path := "/v1/export"
			if len(v) > 0 {
				path += "?" + v.Encode()
			}
			// The whole board: readable by its owner only.
			return downloadTo(path, outPath, 0o600)
		}}
	f := cmd.Flags()
	f.StringVar(&project, "project", "", "only this project's tickets (its prefix); default: every project")
	f.StringSliceVarP(&statuses, "status", "s", nil, "only these statuses")
	f.StringVar(&format, "format", "jsonl", "jsonl (every field, comments, attachment metadata) or csv (one row per ticket, for spreadsheets)")
	f.StringVarP(&outPath, "output", "o", "", "write to this file instead of stdout")
	return cmd
}
