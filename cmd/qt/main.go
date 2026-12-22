// Command qt is cutie: the CLI (talks to a server over HTTP), the
// server itself (`qt serve`) and its admin tools (`qt admin`).
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"runtime/debug"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/cutie-hq/cutie/internal/client"
	"github.com/cutie-hq/cutie/internal/engine"
	"github.com/cutie-hq/cutie/internal/model"
)

var version = "dev"

var (
	asJSON bool
)

// loadTarget resolves the board for commands that talk to one.
func loadTarget(cmd *cobra.Command) error {
	switch cmd.Name() {
	case "help", "completion", cobra.ShellCompRequestCmd, cobra.ShellCompNoDescRequestCmd:
		return nil
	}
	if cmd.Annotations[groupAnnotation] != "" {
		return nil // a bare noun prints its help
	}
	t, err := resolveTarget()
	if errors.Is(err, errNoBoard) && isTTY(os.Stdin) && isTTY(os.Stderr) {
		t, err = offerInit(cmd)
	}
	if err != nil {
		return err
	}
	if t.local {
		if err := ensureDaemon(t.db, true, false); err != nil {
			return err
		}
	}
	tgt = t
	return nil
}

func server() *client.Client { return tgt.client() }

func ctx() context.Context { return context.Background() }

func main() {
	// `go install …@vX.Y.Z` builds carry the module version; prefer it over
	// "dev".
	if bi, ok := debug.ReadBuildInfo(); ok && version == "dev" && strings.HasPrefix(bi.Main.Version, "v") {
		version = bi.Main.Version
	}
	if err := newRoot().Execute(); err != nil {
		var x exitError
		if errors.As(err, &x) {
			os.Exit(x.code)
		}
		os.Exit(1)
	}
}

// Root help groups.
const (
	grpWork      = "work"
	grpParts     = "parts"
	grpWorkspace = "workspace"
	grpSetup     = "setup"
	grpServer    = "server"
)

// newRoot builds the qt command tree. Commands agents type every turn stay
// at the top level; ticket parts, workspace vocabulary, setup and server
// commands nest as noun, then verb.
func newRoot() *cobra.Command {
	root := &cobra.Command{
		Use: "qt", Short: "cutie CLI", Version: version, SilenceUsage: true,
		PersistentPreRunE: func(cmd *cobra.Command, _ []string) error { return loadTarget(cmd) },
	}
	root.PersistentFlags().BoolVar(&globalFlag, "global", false, "use the global login (qt auth login) even where a local board is found")
	root.PersistentFlags().StringVar(&asFlag, "as", "", "local board: act as this name (lease holder, comment author; env CUTIE_AS, default $USER)")
	root.PersistentFlags().BoolVar(&asJSON, "json", false, "print the server's JSON instead of text")
	root.AddGroup(
		&cobra.Group{ID: grpWork, Title: "Ticket work:"},
		&cobra.Group{ID: grpParts, Title: "Ticket parts:"},
		&cobra.Group{ID: grpWorkspace, Title: "Workspace:"},
		&cobra.Group{ID: grpSetup, Title: "Setup:"},
		&cobra.Group{ID: grpServer, Title: "Server:"},
	)
	add := func(id string, cmds ...*cobra.Command) {
		for _, c := range cmds {
			c.GroupID = id
			root.AddCommand(c)
		}
	}
	add(grpWork, claimCmd(), getCmd(), lsCmd(), newCmd(), editCmd(),
		transitionCmd("advance", "Hand off to the next status, or --to a named one (releases your lease; --hold keeps it)"),
		transitionCmd("done", "Complete a ticket; prints what it unblocked"),
		releaseCmd(), heartbeatCmd(), planCmd(), historyCmd(), batchCmd(), watchCmd(), exportCmd(), importCmd(), rmCmd())
	add(grpParts, commentCmd(), attachmentCmd())
	add(grpWorkspace, projectCmd(), labelCmd(), statusCmd(), memberCmd(), workspaceCmd(), ciCmd(), auditCmd())
	add(grpSetup, initCmd(), uiCmd(), authCmd(), configCmd(), mcpCmd())
	add(grpServer, serverCmds()...)
	root.SetHelpCommandGroupID(grpSetup)
	root.SetCompletionCommandGroupID(grpSetup)
	applyExamples(root)
	return root
}

// groupAnnotation marks a noun command made by group.
const groupAnnotation = "qt:group"

// group makes cmd a noun whose verbs are its subcommands. Bare, it prints
// its help. Given anything else it fails as the root does on an unknown
// command: cobra would print the help and exit 0, so a script calling a
// verb that doesn't exist would seem to succeed.
func group(cmd *cobra.Command, verbs ...*cobra.Command) *cobra.Command {
	cmd.AddCommand(verbs...)
	cmd.Args = func(c *cobra.Command, a []string) error {
		if len(a) == 0 {
			return nil
		}
		if c.SuggestionsMinimumDistance <= 0 {
			c.SuggestionsMinimumDistance = 2 // cobra's default
		}
		msg := fmt.Sprintf("unknown command %q for %q", a[0], c.CommandPath())
		if s := c.SuggestionsFor(a[0]); len(s) > 0 {
			msg += "\n\nDid you mean this?\n\t" + strings.Join(s, "\n\t") + "\n"
		}
		return errors.New(msg)
	}
	cmd.RunE = func(c *cobra.Command, _ []string) error { return c.Help() }
	if cmd.Annotations == nil {
		cmd.Annotations = map[string]string{}
	}
	cmd.Annotations[groupAnnotation] = "1"
	return cmd
}

// exitError ends qt with its own exit code. The command has already said why,
// so it sets SilenceErrors before returning one.
type exitError struct{ code int }

func (e exitError) Error() string { return fmt.Sprintf("exit status %d", e.code) }

func printJSON(raw json.RawMessage) error {
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		_, err = os.Stdout.Write(raw)
		return err
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

// call does one request and prints the response: as text by default, or
// the server's JSON with --json.
func call(c *client.Client, method, path string, in any, text show) error {
	var out json.RawMessage
	if err := c.Do(ctx(), method, path, in, &out); err != nil {
		return err
	}
	if asJSON {
		return printJSON(out)
	}
	return text(out)
}

func simpleGet(use, path, short string, text show) *cobra.Command {
	return &cobra.Command{Use: use, Short: short, Args: cobra.NoArgs, RunE: func(*cobra.Command, []string) error {
		return call(server(), "GET", path, nil, text)
	}}
}

func projectCmd() *cobra.Command {
	return group(&cobra.Command{Use: "project", Short: "List and create projects (each owns a ticket id prefix)"},
		simpleGet("ls", "/v1/projects", "List projects (each owns a ticket id prefix)", as(projectsText)),
		&cobra.Command{Use: "add <PREFIX> <name>", Short: "Create a project (admin): its prefix starts every ticket id, e.g. AUTH-12",
			Args: cobra.ExactArgs(2), RunE: func(_ *cobra.Command, a []string) error {
				return call(server(), "POST", "/v1/projects", map[string]string{"prefix": a[0], "name": a[1]}, as(projectCreatedText))
			}})
}

func memberCmd() *cobra.Command {
	var all bool
	var to string
	ls := &cobra.Command{Use: "ls", Short: "List members: who can be assigned (--all adds former members)", Args: cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			path := "/v1/people"
			if all {
				path += "?all=true"
			}
			return call(server(), "GET", path, nil, as(peopleText))
		}}
	ls.Flags().BoolVar(&all, "all", false, "include former members")
	rm := &cobra.Command{Use: "rm <principal>", Short: "Remove a member (admin): revokes their credentials, unassigns their open tickets (--to reassigns them), releases their leases",
		Args: cobra.ExactArgs(1), RunE: func(_ *cobra.Command, a []string) error {
			var body any
			if to != "" {
				body = map[string]string{"transfer_to": to}
			}
			return call(server(), "DELETE", "/v1/members/"+url.PathEscape(a[0]), body, as(func(w io.Writer, r *engine.RemoveResult) {
				memberRemovedText(w, a[0], to, r)
			}))
		}}
	rm.Flags().StringVar(&to, "to", "", "a current member who takes over their todo and active tickets (default: unassign them)")
	return group(&cobra.Command{Use: "member", Short: "List, add and remove workspace members", SuggestFor: []string{"people", "members"}},
		ls,
		&cobra.Command{Use: "add <principal>", Short: "Add a member (admin), or re-add a former one; no credentials are made",
			Args: cobra.ExactArgs(1), RunE: func(_ *cobra.Command, a []string) error {
				return call(server(), "POST", "/v1/members", map[string]string{"principal": a[0]}, func(json.RawMessage) error {
					fmt.Printf("%s is a member\n", a[0])
					return nil
				})
			}},
		rm)
}

func labelCmd() *cobra.Command {
	return group(&cobra.Command{Use: "label", Short: "List the workspace's labels"},
		simpleGet("ls", "/v1/labels", "List labels with usage counts", as(labelsText)))
}

func statusCmd() *cobra.Command {
	return group(&cobra.Command{Use: "status", Short: "List the workspace's statuses"},
		simpleGet("ls", "/v1/statuses", "List statuses", as(statusesText)))
}

func workspaceCmd() *cobra.Command {
	return group(&cobra.Command{Use: "workspace", Short: "Describe the board: its vocabulary and counts", SuggestFor: []string{"vocab", "stats"}},
		simpleGet("show", "/v1/vocabulary", "Projects, statuses, labels and settings", as(vocabText)),
		simpleGet("stats", "/v1/stats", "Workspace counts: by status, ready, blocked, leased", as(statsText)))
}

func claimCmd() *cobra.Command {
	var r client.ClaimRequest
	var next, all bool
	nextFlags := []string{"project", "all-projects", "status", "label", "assignee", "parent"}
	cmd := &cobra.Command{Use: "claim [id...]", Short: "Lease the given tickets (all or none), else the branch's ticket, else (or with --next) the next claimable one", RunE: func(cmd *cobra.Command, a []string) error {
		for _, f := range nextFlags {
			next = next || cmd.Flags().Changed(f)
		}
		if len(a) == 0 && !next {
			if id, err := ticketArg(nil); err == nil {
				a = []string{id}
			}
		}
		if len(a) == 0 {
			if r.Project == "" && !all {
				r.Project = tgt.project
			}
			return call(server(), "POST", "/v1/claim", r, as(claimText))
		}
		for _, f := range append(nextFlags, "next") {
			if cmd.Flags().Changed(f) {
				return fmt.Errorf("--%s applies only to qt claim without ids", f)
			}
		}
		return call(server(), "POST", "/v1/tickets/claim", client.ClaimIDsRequest{IDs: a, TTL: r.TTL}, as(claimIDsText))
	}}
	cmd.Long = `Lease the given tickets (all or none), else the branch's ticket, else (or
with --next) the next claimable one, and print each leased ticket.

Claiming ids that can't all be leased leases none and prints why for each
("not claimed (nothing leased):"); it still exits 0.`
	cmd.Flags().BoolVar(&next, "next", false, "claim the next claimable ticket even on a branch named after one")
	cmd.Flags().BoolVar(&all, "all-projects", false, "claim from every project, not just the default one")
	cmd.Flags().StringVar(&r.Project, "project", "", "only this project's tickets (its prefix; default: the repo's or login's project)")
	cmd.Flags().StringVar(&r.Status, "status", "", "stage queue (default: ready status)")
	cmd.Flags().StringSliceVarP(&r.Labels, "label", "l", nil, "required labels (key:* allowed)")
	cmd.Flags().StringVar(&r.Assignee, "assignee", "", "comma list of me, - (unassigned) and names; any matches, e.g. me,-")
	cmd.Flags().StringVar(&r.Parent, "parent", "", "only children of this ticket")
	cmd.Flags().StringVar(&r.TTL, "ttl", "", "lease length, e.g. 10m (heartbeats renew by it)")
	return cmd
}

func getCmd() *cobra.Command {
	var fields string
	cmd := &cobra.Command{Use: "get [id]", Short: "Show a ticket (default: the one the branch is named after)", Args: cobra.MaximumNArgs(1), RunE: func(_ *cobra.Command, a []string) error {
		id, err := ticketArg(a)
		if err != nil {
			return err
		}
		return call(server(), "GET", "/v1/tickets/"+id+"?fields="+url.QueryEscape(fields), nil, as(ticketText))
	}}
	cmd.Flags().StringVarP(&fields, "fields", "f", "all", "fields: all (comments included), default, +body, +comments, ...")
	return cmd
}

func lsCmd() *cobra.Command {
	v := url.Values{}
	var statuses, labels, categories []string
	var ready, blocked, all bool
	var project, assignee, reporter, parent, text, order, fields, cursor string
	var limit int
	cmd := &cobra.Command{Use: "ls", Short: "List tickets", RunE: func(cmd *cobra.Command, _ []string) error {
		for _, s := range statuses {
			v.Add("status", s)
		}
		for _, l := range labels {
			v.Add("label", l)
		}
		for _, c := range categories {
			v.Add("category", c)
		}
		if cmd.Flags().Changed("ready") {
			v.Set("ready", strconv.FormatBool(ready))
		}
		if cmd.Flags().Changed("blocked") {
			v.Set("blocked", strconv.FormatBool(blocked))
		}
		set := func(k, val string) {
			if val != "" {
				v.Set(k, val)
			}
		}
		if project == "" && !all {
			project = tgt.project
		}
		set("project", project)
		set("assignee", assignee)
		set("reporter", reporter)
		set("parent", parent)
		set("q", text)
		set("order", order)
		set("fields", fields)
		set("cursor", cursor)
		v.Set("limit", strconv.Itoa(limit))
		var raw json.RawMessage
		if err := server().Do(ctx(), "GET", "/v1/tickets?"+v.Encode(), nil, &raw); err != nil {
			return err
		}
		if asJSON {
			return printJSON(raw)
		}
		if fields != "" {
			var page struct {
				Items      []engine.View `json:"items"`
				Total      uint64        `json:"total"`
				NextCursor string        `json:"next_cursor"`
				Match      string        `json:"match"`
				EveryWord  uint64        `json:"every_word"`
			}
			if err := json.Unmarshal(raw, &page); err != nil {
				return err
			}
			ticketsText(os.Stdout, page.Items)
			pageHints(len(page.Items), page.Total, page.NextCursor, page.Match, page.EveryWord)
			return nil
		}
		var page client.Page
		if err := json.Unmarshal(raw, &page); err != nil {
			return err
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		for _, t := range page.Items {
			flag := ""
			if t.Ready {
				flag = "ready"
			}
			p := ""
			if t.Priority != nil {
				p = "P" + strconv.Itoa(*t.Priority)
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", t.ID, t.Status, p, flag, t.Assignee, t.Title, strings.Join(t.Labels, ","))
		}
		tw.Flush()
		pageHints(len(page.Items), page.Total, page.NextCursor, page.Match, page.EveryWord)
		return nil
	}}
	f := cmd.Flags()
	f.StringVar(&project, "project", "", "only this project's tickets (its prefix; default: the repo's or login's project)")
	f.BoolVar(&all, "all-projects", false, "every project, not just the default one")
	f.StringSliceVarP(&statuses, "status", "s", nil, "status names")
	f.StringSliceVarP(&labels, "label", "l", nil, "labels (all must match; key:* allowed)")
	f.StringSliceVar(&categories, "category", nil, "todo, active, done, cancelled")
	f.BoolVar(&ready, "ready", false, "only claimable tickets")
	f.BoolVar(&blocked, "blocked", false, "only tickets with open dependencies")
	f.StringVar(&assignee, "assignee", "", "comma list of me, - (unassigned) and names; any matches, e.g. me,-")
	f.StringVar(&reporter, "reporter", "", "who created the ticket: name or me")
	f.StringVar(&parent, "parent", "", "children of this ticket")
	f.StringVarP(&text, "query", "q", "", "full-text search over title, body and comments: words stemmed, word* for prefix, no other operators")
	f.StringVar(&order, "order", "", "relevance (default with -q), n (default otherwise), -n or priority")
	f.StringVar(&fields, "fields", "", "fields to return, never comments; prints each ticket as qt get does")
	f.IntVar(&limit, "limit", 50, "max results")
	f.StringVar(&cursor, "cursor", "", "page cursor")
	return cmd
}

func readBody(body, file string) (string, error) {
	if file == "" {
		return body, nil
	}
	var b []byte
	var err error
	if file == "-" {
		b, err = io.ReadAll(os.Stdin)
	} else {
		b, err = os.ReadFile(file)
	}
	return string(b), err
}

func newCmd() *cobra.Command {
	var project, body, bodyFile, status, assignee, parent string
	var labels, deps, links []string
	var priority int
	cmd := &cobra.Command{Use: "new <title>", Short: "Create a ticket", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, a []string) error {
		b, err := readBody(body, bodyFile)
		if err != nil {
			return err
		}
		in := map[string]any{"title": a[0]}
		put := func(k string, v any, ok bool) {
			if ok {
				in[k] = v
			}
		}
		if project == "" {
			project = tgt.project
		}
		put("project", project, project != "")
		put("body", b, b != "")
		put("status", status, status != "")
		put("assignee", assignee, assignee != "")
		put("parent", parent, parent != "")
		put("labels", labels, len(labels) > 0)
		put("depends_on", deps, len(deps) > 0)
		if len(links) > 0 {
			ls, err := parseLinks(links)
			if err != nil {
				return err
			}
			in["links"] = ls
		}
		put("priority", priority, cmd.Flags().Changed("priority"))
		return call(server(), "POST", "/v1/tickets", in, as(createdText))
	}}
	f := cmd.Flags()
	f.StringVar(&project, "project", "", "project prefix (default: the repo's or login's project; required when there are several and no default)")
	f.StringVarP(&body, "body", "b", "", "body (markdown)")
	f.StringVar(&bodyFile, "body-file", "", "read body from file (- for stdin)")
	f.StringVar(&status, "status", "", "initial status")
	f.StringVar(&assignee, "assignee", "", "owner: me or a member's principal")
	f.StringVar(&parent, "parent", "", "parent ticket")
	f.StringSliceVarP(&labels, "label", "l", nil, "labels")
	f.StringSliceVarP(&deps, "dep", "d", nil, "depends on")
	f.StringArrayVar(&links, "link", nil, "TYPE=TICKET or TYPE=URL, e.g. relates=T-12 or mr=https://… (repeatable)")
	f.IntVarP(&priority, "priority", "p", 2, "0 (urgent) – 3")
	return cmd
}

// parseLinks reads TYPE=TARGET link flags: a TARGET with "://" is a URL,
// anything else a ticket id.
func parseLinks(in []string) ([]map[string]string, error) {
	out := make([]map[string]string, 0, len(in))
	for _, v := range in {
		typ, target, ok := strings.Cut(v, "=")
		if !ok || typ == "" || target == "" {
			return nil, fmt.Errorf("link %q: want TYPE=TICKET or TYPE=URL, e.g. relates=T-12 or mr=https://…", v)
		}
		key := "id"
		if strings.Contains(target, "://") {
			key = "url"
		}
		out = append(out, map[string]string{"type": typ, key: target})
	}
	return out, nil
}

func editCmd() *cobra.Command {
	var title, body, bodyFile, status, assignee, parent string
	var addL, rmL, addD, rmD, addLk, rmLk []string
	var priority int
	var ifVersion uint64
	cmd := &cobra.Command{Use: "edit <id>", Short: "Patch a ticket", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, a []string) error {
		in := map[string]any{}
		ch := cmd.Flags().Changed
		if ch("title") {
			in["title"] = title
		}
		if ch("body") || ch("body-file") {
			b, err := readBody(body, bodyFile)
			if err != nil {
				return err
			}
			in["body"] = b
		}
		if ch("status") {
			in["status"] = status
		}
		if ch("assignee") {
			in["assignee"] = assignee
		}
		if ch("parent") {
			in["parent"] = parent
		}
		if ch("priority") {
			in["priority"] = priority
		}
		if ch("if-version") {
			in["if_version"] = ifVersion
		}
		for k, v := range map[string][]string{"add_labels": addL, "remove_labels": rmL, "add_depends_on": addD, "remove_depends_on": rmD} {
			if len(v) > 0 {
				in[k] = v
			}
		}
		for k, v := range map[string][]string{"add_links": addLk, "remove_links": rmLk} {
			if len(v) > 0 {
				ls, err := parseLinks(v)
				if err != nil {
					return err
				}
				in[k] = ls
			}
		}
		return call(server(), "PATCH", "/v1/tickets/"+a[0], in, as(editText))
	}}
	f := cmd.Flags()
	f.StringVar(&title, "title", "", "")
	f.StringVarP(&body, "body", "b", "", "replace body")
	f.StringVar(&bodyFile, "body-file", "", "replace body from file (- for stdin)")
	f.StringVar(&status, "status", "", "")
	f.StringVar(&assignee, "assignee", "", "me or a member's principal; empty to unassign")
	f.StringVar(&parent, "parent", "", "empty to clear")
	f.IntVarP(&priority, "priority", "p", 2, "")
	f.StringSliceVar(&addL, "add-label", nil, "")
	f.StringSliceVar(&rmL, "rm-label", nil, "")
	f.StringSliceVar(&addD, "add-dep", nil, "")
	f.StringSliceVar(&rmD, "rm-dep", nil, "")
	f.StringArrayVar(&addLk, "add-link", nil, "TYPE=TICKET or TYPE=URL, e.g. mr=https://… (repeatable)")
	f.StringArrayVar(&rmLk, "rm-link", nil, "TYPE=TICKET or TYPE=URL (repeatable)")
	f.Uint64Var(&ifVersion, "if-version", 0, "fail unless the ticket is at this version")
	return cmd
}

func transitionCmd(use, short string) *cobra.Command {
	path := map[string]string{"advance": "advance", "done": "complete"}[use]
	var to, merged string
	var hold bool
	cmd := &cobra.Command{Use: use + " [id]", Short: short, Args: cobra.MaximumNArgs(1), RunE: func(c *cobra.Command, a []string) error {
		var ids []string
		if c.Flags().Changed("merged") {
			if len(a) > 0 {
				return fmt.Errorf("--merged takes the ticket from the commit, so it takes no id (got %q); to name a commit, use --merged=<rev>", a[0])
			}
			if use == "advance" && to == "" {
				return errors.New("advance --merged needs --to <status>: a retried job would advance the ticket again")
			}
			found, none, err := mergedTickets(merged)
			if err != nil {
				return err
			}
			if len(found) == 0 {
				fmt.Fprintf(os.Stderr, "qt: no ticket in %s; nothing to do\n", none)
				return nil
			}
			// One line per source, so a surprise is easy to trace.
			for i := 0; i < len(found); {
				var group []string
				j := i
				for ; j < len(found) && found[j].from == found[i].from; j++ {
					group = append(group, found[j].id)
				}
				fmt.Fprintf(os.Stderr, "(%s from %s)\n", strings.Join(group, ", "), found[i].from)
				ids = append(ids, group...)
				i = j
			}
		} else {
			id, err := ticketArg(a)
			if err != nil {
				return err
			}
			ids = []string{id}
		}
		var in any
		if to != "" || hold {
			m := map[string]any{} // only what's set: a server without hold rejects the field
			if to != "" {
				m["to"] = to
			}
			if hold {
				m["hold"] = true
			}
			in = m
		}
		if len(ids) == 1 && !c.Flags().Changed("merged") {
			return call(server(), "POST", "/v1/tickets/"+ids[0]+"/"+path, in, as(transitionText))
		}
		// --merged: a ticket the board doesn't have is a note, not a failure,
		// so a merge never fails the pipeline over a stray id; anything else
		// fails the run once every id has been tried.
		srv := server()
		var errs []error
		for _, id := range ids {
			err := call(srv, "POST", "/v1/tickets/"+id+"/"+path, in, as(transitionText))
			switch {
			case client.Code(err) == model.CodeNotFound:
				fmt.Fprintf(os.Stderr, "qt: %s isn't on this board; skipped\n", id)
			case err != nil:
				errs = append(errs, fmt.Errorf("%s: %w", id, err))
			}
		}
		return errors.Join(errs...)
	}}
	cmd.Flags().StringVar(&merged, "merged", "", "take the tickets from the commit at `rev` (default HEAD), or from each merge in a range from..to, for a post-merge CI job; no ticket there is a note, exit 0")
	cmd.Flags().Lookup("merged").NoOptDefVal = "HEAD"
	if use == "advance" {
		cmd.Flags().StringVar(&to, "to", "", "target status (default: the next one)")
		cmd.Flags().BoolVar(&hold, "hold", false, "keep your lease in the new status (you must hold it)")
	}
	return cmd
}

func releaseCmd() *cobra.Command {
	return &cobra.Command{Use: "release [id]", Short: "Give up your lease", Args: cobra.MaximumNArgs(1), RunE: func(_ *cobra.Command, a []string) error {
		id, err := ticketArg(a)
		if err != nil {
			return err
		}
		return call(server(), "POST", "/v1/tickets/"+id+"/release", nil, as(releasedText))
	}}
}

func heartbeatCmd() *cobra.Command {
	return &cobra.Command{Use: "heartbeat [id]", Short: "Extend your lease by its own length (the ttl it was claimed with)", Args: cobra.MaximumNArgs(1), RunE: func(_ *cobra.Command, a []string) error {
		id, err := ticketArg(a)
		if err != nil {
			return err
		}
		return call(server(), "POST", "/v1/tickets/"+id+"/heartbeat", nil, as(heartbeatText))
	}}
}

func commentCmd() *cobra.Command {
	cmd := commentAddCmd("comment [id] (<text> | --body-file <file>)", "Comment on a ticket (qt comment [id] <text> is short for comment add)")
	cmd.Long = `Comment on a ticket: qt comment [id] <text> is short for qt comment add
[id] <text>. The ticket defaults to the one the branch is named after.

--body-file <file> reads the text from a file instead (- for stdin), which
spares long Markdown the shell's quoting. A text of exactly "-" is refused:
it is not stdin.

Only the first argument is matched against add and rm, so on the ticket's
branch a comment that is exactly "add" or "rm" needs --: qt comment -- add`
	cmd.AddCommand(commentAddCmd("add [id] (<text> | --body-file <file>)", "Add a comment (default ticket: the one the branch is named after)"), commentRmCmd())
	return cmd
}

func commentAddCmd(use, short string) *cobra.Command {
	var outcome, bodyFile string
	cmd := &cobra.Command{Use: use, Short: short, Args: cobra.RangeArgs(0, 2), RunE: func(_ *cobra.Command, a []string) error {
		var text string
		if bodyFile != "" {
			// The arguments are only the ticket: any text beside the file is a mistake.
			if len(a) > 0 {
				if _, _, err := model.SplitID(a[0]); len(a) == 2 || err != nil {
					return errors.New("comment text and --body-file together: give one")
				}
			}
			b, err := readBody("", bodyFile)
			if err != nil {
				return err
			}
			text = b
		} else {
			// A lone ticket id is a comment missing its text, not one saying "T-12".
			if len(a) == 0 {
				return errors.New("missing comment text: qt comment [id] \"<text>\" or --body-file <file>")
			}
			if _, _, err := model.SplitID(a[0]); len(a) == 1 && err == nil {
				return fmt.Errorf("missing comment text: qt comment %s \"<text>\" or --body-file <file> (or qt comment \"<text>\" on the ticket's branch)", a[0])
			}
			text, a = a[len(a)-1], a[:len(a)-1]
			if text == "-" {
				return errors.New(`comment text "-" is not stdin: use --body-file - to read the comment from stdin`)
			}
		}
		id, err := ticketArg(a)
		if err != nil {
			return err
		}
		body := map[string]string{"body": text}
		if outcome != "" {
			body["outcome"] = outcome
		}
		return call(server(), "POST", "/v1/tickets/"+id+"/comments", body, as(commentedText))
	}}
	cmd.Flags().StringVar(&outcome, "outcome", "", "passed or failed: this comment is your stage's result, a report to whoever drives the ticket")
	cmd.Flags().StringVar(&bodyFile, "body-file", "", "read the comment from a file (- for stdin) instead of the text argument")
	return cmd
}

func commentRmCmd() *cobra.Command {
	var yes bool
	cmd := &cobra.Command{Use: "rm [id] <comment>", Short: "Permanently delete a comment (yours, or any as admin); cannot be undone (ids: qt get -f +comments)",
		Args: cobra.RangeArgs(1, 2), RunE: func(_ *cobra.Command, a []string) error {
			id, n, err := partArgs(a, "comment")
			if err != nil {
				return err
			}
			if !yes && !confirm(fmt.Sprintf("Delete comment %d on %s? This cannot be undone. [y/N] ", n, id)) {
				return errNotDeleted
			}
			return call(server(), "DELETE", fmt.Sprintf("/v1/tickets/%s/comments/%d", url.PathEscape(id), n), nil, as(deletedText))
		}}
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "skip the confirmation prompt")
	return cmd
}

// partArgs splits [id] <n>, a ticket part's arguments: the ticket defaults
// to the branch's, and n (a comment or attachment id) is a positive number.
func partArgs(a []string, what string) (string, uint64, error) {
	n, err := strconv.ParseUint(a[len(a)-1], 10, 64)
	if err != nil || n == 0 {
		article := "a"
		if what == "attachment" {
			article = "an"
		}
		return "", 0, fmt.Errorf("%s must be %s %s id (a positive number), got %q", what, article, what, a[len(a)-1])
	}
	id, err := ticketArg(a[:len(a)-1])
	return id, n, err
}

func rmCmd() *cobra.Command {
	var yes bool
	cmd := &cobra.Command{Use: "rm <id>", Short: "Permanently delete a ticket (admin); cannot be undone", Args: cobra.ExactArgs(1), RunE: func(_ *cobra.Command, a []string) error {
		c := server()
		var t struct {
			ID      string `json:"id"`
			Title   string `json:"title"`
			Version uint64 `json:"version"`
		}
		if err := c.Do(ctx(), "GET", "/v1/tickets/"+url.PathEscape(a[0])+"?fields=id,title,version", nil, &t); err != nil {
			return err
		}
		if !yes && !confirm(fmt.Sprintf("Delete %s %q? This cannot be undone. Cancel it instead to keep it. [y/N] ", t.ID, t.Title)) {
			return errNotDeleted
		}
		return call(c, "DELETE", "/v1/tickets/"+url.PathEscape(t.ID)+"?if_version="+strconv.FormatUint(t.Version, 10), nil, as(deletedText))
	}}
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "skip the confirmation prompt")
	return cmd
}

// pageHints tells stderr that qt ls returned partial matches or has more
// pages.
func pageHints(n int, total uint64, next, match string, everyWord uint64) {
	switch {
	case match == "any" && everyWord > 0:
		fmt.Fprintf(os.Stderr, "(the first %d have every word; the rest have some of them, best first)\n", everyWord)
	case match == "any":
		fmt.Fprintln(os.Stderr, "(no ticket has every word; these have some of them, best first)")
	}
	if next != "" {
		fmt.Fprintf(os.Stderr, "(%d of %d; next: --cursor %s)\n", n, total, next)
	}
}

// errNotDeleted makes an unconfirmed delete exit non-zero, so a script can't
// mistake it for a delete.
var errNotDeleted = errors.New("not deleted (pass --yes to skip the prompt)")

// confirm asks on stderr and reads one line from stdin; only y/yes agrees.
func confirm(prompt string) bool {
	fmt.Fprint(os.Stderr, prompt)
	line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "y", "yes":
		return true
	}
	return false
}

func planCmd() *cobra.Command {
	return &cobra.Command{Use: "plan <id>", Short: "Show parallel waves and the critical path", Args: cobra.ExactArgs(1), RunE: func(_ *cobra.Command, a []string) error {
		var raw json.RawMessage
		if err := server().Do(ctx(), "GET", "/v1/plan/"+a[0], nil, &raw); err != nil {
			return err
		}
		if asJSON {
			return printJSON(raw)
		}
		var p struct {
			Waves [][]struct {
				ID, Title, Status string
				Ready             bool
				LeasedBy          string `json:"leased_by"`
			} `json:"waves"`
			CriticalPath     []string `json:"critical_path"`
			Done             []string `json:"done"`
			ExternalBlockers []string `json:"external_blockers"`
		}
		if err := json.Unmarshal(raw, &p); err != nil {
			return err
		}
		for i, w := range p.Waves {
			fmt.Printf("wave %d:\n", i+1)
			for _, n := range w {
				extra := ""
				if n.Ready {
					extra = " (ready)"
				}
				if n.LeasedBy != "" {
					extra = " (leased by " + n.LeasedBy + ")"
				}
				fmt.Printf("  %-8s %-12s %s%s\n", n.ID, n.Status, n.Title, extra)
			}
		}
		if len(p.CriticalPath) > 0 {
			fmt.Printf("critical path: %s\n", strings.Join(p.CriticalPath, " → "))
		}
		if len(p.ExternalBlockers) > 0 {
			fmt.Printf("blocked outside this plan by: %s\n", strings.Join(p.ExternalBlockers, ", "))
		}
		if len(p.Done) > 0 {
			fmt.Printf("done: %d\n", len(p.Done))
		}
		return nil
	}}
}

func batchCmd() *cobra.Command {
	var file string
	cmd := &cobra.Command{Use: "batch -f <file|->", Short: "Apply an atomic batch ({\"ops\":[...]} or a bare array)", Args: cobra.NoArgs, RunE: func(*cobra.Command, []string) error {
		raw, err := readBody("", file)
		if err != nil {
			return err
		}
		body := strings.TrimSpace(raw)
		if strings.HasPrefix(body, "[") {
			body = `{"ops":` + body + `}`
		}
		body = withDefaultProject(body, tgt.project)
		// The op kinds, in order, say how to print each result.
		var req struct {
			Ops []struct {
				Op string `json:"op"`
			} `json:"ops"`
		}
		_ = json.Unmarshal([]byte(body), &req)
		ops := make([]string, len(req.Ops))
		for i, o := range req.Ops {
			ops[i] = o.Op
		}
		return call(server(), "POST", "/v1/batch", json.RawMessage(body), batchText(ops))
	}}
	cmd.Flags().StringVarP(&file, "file", "f", "-", "batch JSON file (- for stdin)")
	return cmd
}

// withDefaultProject fills the default project into each create op that
// names none, as qt new does. With no default, or a body that isn't a batch
// of objects, the body goes out unchanged for the server to judge.
func withDefaultProject(body, project string) string {
	if project == "" {
		return body
	}
	var req map[string]json.RawMessage
	var ops []map[string]json.RawMessage
	if json.Unmarshal([]byte(body), &req) != nil || json.Unmarshal(req["ops"], &ops) != nil {
		return body
	}
	p, _ := json.Marshal(project)
	for _, o := range ops {
		var kind string
		_ = json.Unmarshal(o["op"], &kind)
		if _, named := o["project"]; kind == "create" && !named {
			o["project"] = p
		}
	}
	req["ops"], _ = json.Marshal(ops)
	b, _ := json.Marshal(req)
	return string(b)
}

func historyCmd() *cobra.Command {
	var since string
	var limit int
	cmd := &cobra.Command{Use: "history <id>", Short: "Show everything that happened to a ticket", Args: cobra.ExactArgs(1), RunE: func(_ *cobra.Command, a []string) error {
		q := url.Values{"limit": {strconv.Itoa(limit)}}
		if since != "" {
			q.Set("since", since)
		}
		var raw json.RawMessage
		if err := server().Do(ctx(), "GET", "/v1/tickets/"+a[0]+"/history?"+q.Encode(), nil, &raw); err != nil {
			return err
		}
		if asJSON {
			return printJSON(raw)
		}
		var h struct {
			Events     []client.Event `json:"events"`
			NextCursor uint64         `json:"next_cursor"`
		}
		if err := json.Unmarshal(raw, &h); err != nil {
			return err
		}
		for _, e := range h.Events {
			fmt.Println(eventLine(e, "2006-01-02 15:04:05"))
		}
		if h.NextCursor != 0 {
			fmt.Fprintf(os.Stderr, "(more: --since %d)\n", h.NextCursor)
		}
		return nil
	}}
	cmd.Flags().StringVar(&since, "since", "", "only events after this cursor")
	cmd.Flags().IntVar(&limit, "limit", 200, "max events")
	return cmd
}
