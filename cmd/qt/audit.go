package main

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"
	"unicode"

	"github.com/spf13/cobra"

	"github.com/cutie-hq/cutie/internal/control"
)

// auditCmd reads the workspace's audit log (GET /v1/audit, admin): who
// changed tokens, members, sign-ins and CI trust, newest first.
func auditCmd() *cobra.Command {
	var actor, since string
	var actions []string
	var cursor uint64
	var limit int
	cmd := &cobra.Command{
		Use:   "audit",
		Short: "Show who changed tokens, members, sign-ins and CI trust, newest first (admin)",
		Long: "Reads the workspace's audit log: tokens minted, rotated and revoked; members invited and removed; " +
			"sign-ins; device and MCP client approvals; CI policies added and removed. Each line names the actor " +
			"and the credential they used (token:<id>, session:<id>, qt admin, ci:<policy>, oidc, oauth:<client>). " +
			"Ticket changes are in qt history and qt watch.",
		Args: cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			q := url.Values{"limit": {strconv.Itoa(limit)}}
			if actor != "" {
				q.Set("actor", actor)
			}
			if len(actions) > 0 {
				q.Set("action", strings.Join(actions, ","))
			}
			if since != "" {
				t, err := time.Parse(time.RFC3339, since)
				if err != nil {
					d, derr := time.ParseDuration(since)
					if derr != nil {
						return fmt.Errorf("--since: want an RFC 3339 time or a duration such as 24h")
					}
					t = time.Now().Add(-d)
				}
				q.Set("since", t.UTC().Format(time.RFC3339Nano))
			}
			if cursor != 0 {
				q.Set("cursor", strconv.FormatUint(cursor, 10))
			}
			var raw json.RawMessage
			if err := server().Do(ctx(), "GET", "/v1/audit?"+q.Encode(), nil, &raw); err != nil {
				return err
			}
			if asJSON {
				return printJSON(raw)
			}
			var r struct {
				Entries    []control.AuditEntry `json:"entries"`
				NextCursor uint64               `json:"next_cursor"`
			}
			if err := json.Unmarshal(raw, &r); err != nil {
				return err
			}
			if len(r.Entries) == 0 {
				fmt.Println("no audit entries")
				return nil
			}
			tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
			for _, e := range r.Entries {
				var detail []string
				for _, k := range slices.Sorted(maps.Keys(e.Detail)) {
					detail = append(detail, k+"="+printable(e.Detail[k]))
				}
				line := strings.Join([]string{e.At.Local().Format("2006-01-02 15:04:05"), printable(cmp.Or(e.Actor, "-")), printable(e.Via), e.Action, printable(cmp.Or(e.Target, "-"))}, "\t")
				if len(detail) > 0 {
					line += "\t" + strings.Join(detail, " ")
				}
				fmt.Fprintln(tw, line)
			}
			tw.Flush()
			if r.NextCursor != 0 {
				fmt.Fprintf(os.Stderr, "(more: --cursor %d)\n", r.NextCursor)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&actor, "actor", "", "only this principal's actions")
	cmd.Flags().StringSliceVar(&actions, "action", nil, "only these actions, e.g. token.minted,token.revoked")
	cmd.Flags().StringVar(&since, "since", "", "only entries since this RFC 3339 time, or this long ago (24h)")
	cmd.Flags().Uint64Var(&cursor, "cursor", 0, "entries older than this (the cursor a previous page printed)")
	cmd.Flags().IntVar(&limit, "limit", 50, "max entries (1-500)")
	return cmd
}

// printable escapes control characters (a terminal escape sequence in a
// token name, say) so an audit line shows what was stored.
func printable(s string) string {
	if strings.IndexFunc(s, unicode.IsControl) < 0 {
		return s
	}
	q := strconv.Quote(s)
	return q[1 : len(q)-1]
}
