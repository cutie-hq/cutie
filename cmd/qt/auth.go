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
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/cutie-hq/cutie/internal/client"
)

// errNotLoggedIn is qt auth status (and anything hosted) with no login.
var errNotLoggedIn = errors.New("not logged in: run qt auth login (or set CUTIE_URL and CUTIE_TOKEN)")

func authCmd() *cobra.Command {
	return group(&cobra.Command{
		Use:        "auth",
		SuggestFor: []string{"me"},
		Short:      "Log in to a quick-ticket server (the global login used outside local boards)",
		// These manage the login itself, so they need no resolved board.
		PersistentPreRunE: func(*cobra.Command, []string) error { return nil },
	}, authLoginCmd(), authLogoutCmd(), authStatusCmd())
}

// me is GET /v1/me.
type me struct {
	Principal string `json:"principal"`
	Workspace string `json:"workspace"`
	Scope     string `json:"scope"`
}

// isTTY reports whether r is an interactive terminal.
func isTTY(r io.Reader) bool {
	f, ok := r.(*os.File)
	return ok && term.IsTerminal(int(f.Fd()))
}

// prompter asks questions on stderr and reads answers from stdin.
type prompter struct {
	in  io.Reader
	br  *bufio.Reader
	out io.Writer
}

func newPrompter(cmd *cobra.Command) *prompter {
	return &prompter{in: cmd.InOrStdin(), br: bufio.NewReader(cmd.InOrStdin()), out: cmd.ErrOrStderr()}
}

// line asks for a value; an empty answer keeps def.
func (p *prompter) line(q, def string) string {
	if def != "" {
		fmt.Fprintf(p.out, "%s [%s]: ", q, def)
	} else {
		fmt.Fprintf(p.out, "%s: ", q)
	}
	s, _ := p.br.ReadString('\n')
	if s = strings.TrimSpace(s); s == "" {
		return def
	}
	return s
}

// secret asks for a value, echoing a * per character typed or pasted.
func (p *prompter) secret(q string) (string, error) {
	fmt.Fprintf(p.out, "%s: ", q)
	f, ok := p.in.(*os.File)
	if !ok {
		return "", errors.New("no terminal to read the token from: pass --token or --token-stdin")
	}
	s, err := readMasked(f, p.out)
	fmt.Fprintln(p.out)
	return strings.TrimSpace(s), err
}

// readMasked reads a line from the terminal f in raw mode, writing a * to out
// for each character. Backspace erases, Ctrl-U clears, Ctrl-C aborts, and
// escape sequences (arrow keys, bracketed-paste markers) are skipped.
func readMasked(f *os.File, out io.Writer) (string, error) {
	fd := int(f.Fd())
	old, err := term.MakeRaw(fd)
	if err != nil {
		return "", err
	}
	defer term.Restore(fd, old)
	var line []rune
	const (
		plain = iota
		esc   // after ESC
		seq   // inside ESC [ … or ESC O …, until the final byte
	)
	state := plain
	br := bufio.NewReader(f)
	for {
		r, _, err := br.ReadRune()
		if err != nil {
			return "", err
		}
		switch state {
		case esc:
			state = plain
			if r == '[' || r == 'O' {
				state = seq
			}
			continue
		case seq:
			if r >= 0x40 && r <= 0x7e {
				state = plain
			}
			continue
		}
		switch {
		case r == '\r' || r == '\n':
			return string(line), nil
		case r == 0x1b:
			state = esc
		case r == 3: // Ctrl-C
			return "", errors.New("interrupted")
		case r == 4 && len(line) == 0: // Ctrl-D
			return "", io.EOF
		case r == 0x7f || r == '\b':
			if len(line) > 0 {
				line = line[:len(line)-1]
				io.WriteString(out, "\b \b")
			}
		case r == 0x15: // Ctrl-U
			io.WriteString(out, strings.Repeat("\b \b", len(line)))
			line = line[:0]
		case r < 0x20:
		default:
			line = append(line, r)
			io.WriteString(out, "*")
		}
	}
}

type projectInfo struct {
	Prefix string `json:"prefix"`
	Name   string `json:"name"`
}

func listProjects(c *client.Client) ([]projectInfo, error) {
	var out struct {
		Projects []projectInfo `json:"projects"`
	}
	err := c.Do(context.Background(), "GET", "/v1/projects", nil, &out)
	return out.Projects, err
}

// projectList renders projects as "T (Main), OPS (Operations)", leaving out
// a name that just repeats the prefix.
func projectList(ps []projectInfo) string {
	s := make([]string, len(ps))
	for i, p := range ps {
		s[i] = p.Prefix
		if p.Name != "" && !strings.EqualFold(p.Name, p.Prefix) {
			s[i] += " (" + p.Name + ")"
		}
	}
	return strings.Join(s, ", ")
}

// yes asks a yes/no question; only y/yes agrees.
func (p *prompter) yes(q string) bool {
	switch strings.ToLower(p.line(q+" [y/N]", "")) {
	case "y", "yes":
		return true
	}
	return false
}

// checkProject resolves a project's prefix (any case) to the board's prefix.
// The project's name is accepted too.
func checkProject(c *client.Client, prefix string) (string, error) {
	ps, err := listProjects(c)
	if err != nil {
		return "", err
	}
	return matchProject(ps, prefix)
}

func matchProject(ps []projectInfo, s string) (string, error) {
	for _, p := range ps {
		if strings.EqualFold(p.Prefix, s) {
			return p.Prefix, nil
		}
	}
	for _, p := range ps {
		if strings.EqualFold(p.Name, s) {
			return p.Prefix, nil
		}
	}
	if len(ps) == 0 {
		return "", fmt.Errorf("no project %q: this board has no projects yet", s)
	}
	return "", fmt.Errorf("no project %q; give its ticket prefix (projects: %s)", s, projectList(ps))
}

// chooseProject settles the login's default project among the server's
// projects ps. --project (flagSet, value flag; "" clears) wins. Otherwise a
// terminal prompts with saved, the project kept from the same server's
// previous login, as the default; without one, saved is kept. A saved project
// the server no longer has is dropped with a warning, before any prompt,
// rather than failing the login.
func chooseProject(p *prompter, ps []projectInfo, flag string, flagSet, tty bool, saved string) (string, error) {
	project := flag
	if !flagSet {
		if saved != "" {
			if _, err := matchProject(ps, saved); err != nil {
				fmt.Fprintf(p.out, "The saved default project %s is gone from this server; dropping it.\n", saved)
				saved = ""
			}
		}
		project = saved
		if tty && len(ps) > 0 {
			fmt.Fprintf(p.out, "Projects: %s\n", projectList(ps))
			ex := ps[0].Prefix
			hint := "blank for none"
			if saved != "" {
				hint = "--project '' clears it"
			}
			project = p.line(fmt.Sprintf("Default project: its ticket prefix, e.g. %s for %s-12 (%s)", ex, ex, hint), saved)
		}
	}
	if project == "" {
		return "", nil
	}
	return matchProject(ps, project)
}

// normalizeURL keeps only the origin of a server URL, so a web address pasted
// from the browser (https://host/board) still names the API base.
func normalizeURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", fmt.Errorf("server URL %q: want http(s)://host[:port]", raw)
	}
	return u.Scheme + "://" + u.Host, nil
}

func authLoginCmd() *cobra.Command {
	var srvURL, token, project string
	var tokenStdin, device, noBrowser bool
	cmd := &cobra.Command{
		Use:   "login",
		Short: "Sign in to a server through the browser (or with a token), and optionally pick a default project",
		Long: `Signs in through the browser: qt shows a link and a code, you approve it in
the web UI (signed in), and qt gets a token of its own, named for this
machine. Signing in again from this machine replaces that token; it stops
working after 90 days unused, or when revoked in Settings -> Agent tokens.

With --token or --token-stdin, or when the server has no browser sign-in
(no OIDC), it uses a token you paste instead.

Saves the login in the user's qt config (~/.config/cutie/config.json, mode 0600)
after checking the token against the server and the project against its
projects. Prompts for what the flags leave out when run in a terminal.

Signing in again to the same server URL keeps the saved default project
unless --project is given; --project '' clears it.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			g, err := loadGlobal()
			if err != nil {
				return err
			}
			p := newPrompter(cmd)
			tty := isTTY(cmd.InOrStdin()) && !tokenStdin
			def, prev := "", g.login()
			if prev != nil {
				def = prev.URL
			}
			if srvURL == "" {
				if !tty {
					return errors.New("--url is required (no terminal to ask on)")
				}
				srvURL = p.line("Server URL", def)
			}
			if srvURL, err = normalizeURL(srvURL); err != nil {
				return err
			}
			switch {
			case tokenStdin:
				b, err := io.ReadAll(cmd.InOrStdin())
				if err != nil {
					return err
				}
				token = strings.TrimSpace(string(b))
			case token == "":
				token, err = deviceLogin(cmd.Context(), p.out, srvURL, "qt-cli", !noBrowser)
				switch {
				case errors.Is(err, errNoDeviceLogin) && !device && tty:
					fmt.Fprintln(p.out, "This server has no browser sign-in (it needs OIDC): paste a token instead.")
					if token, err = p.secret("Token (cutie_...)"); err != nil {
						return err
					}
				case errors.Is(err, errNoDeviceLogin) && !device:
					return fmt.Errorf("%w: pass --token-stdin", errNoDeviceLogin)
				case err != nil:
					return err
				}
			}
			if token == "" {
				return errors.New("no token: pass --token or --token-stdin")
			}
			c := client.New(srvURL, token)
			var who me
			if err := c.Do(context.Background(), "GET", "/v1/me", nil, &who); err != nil {
				return fmt.Errorf("checking the token at %s: %w", srvURL, err)
			}
			// Signing in again to the same server keeps the saved project
			// unless --project says otherwise.
			saved := ""
			if prev != nil && prev.URL == srvURL {
				saved = prev.Project
			}
			flagSet := cmd.Flags().Changed("project")
			if project != "" || saved != "" || tty {
				ps, err := listProjects(c)
				if err != nil {
					return err
				}
				if project, err = chooseProject(p, ps, project, flagSet, tty, saved); err != nil {
					return err
				}
			}
			g.setLogin(&login{URL: srvURL, Token: token, Project: project})
			if err := saveGlobal(g); err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			fmt.Fprintf(out, "Logged in to %s as %s (workspace %s, scope %s)", srvURL, who.Principal, who.Workspace, who.Scope)
			if project != "" {
				fmt.Fprintf(out, "; default project %s", project)
			}
			fmt.Fprintln(out)
			return nil
		},
	}
	f := cmd.Flags()
	f.StringVar(&srvURL, "url", "", "server URL, e.g. https://cutie.example.com")
	f.StringVar(&token, "token", "", "API token (prefer --token-stdin: flags show up in ps and shell history)")
	f.BoolVar(&tokenStdin, "token-stdin", false, "read the token from stdin")
	f.StringVar(&project, "project", "", "default project prefix for repos with no mapping (kept on signing in again to the same URL; '' clears it)")
	f.BoolVar(&device, "device", false, "sign in through the browser only: fail rather than ask for a token")
	f.BoolVar(&noBrowser, "no-browser", false, "print the sign-in link without opening a browser")
	cmd.MarkFlagsMutuallyExclusive("token", "token-stdin", "device")
	return cmd
}

func authLogoutCmd() *cobra.Command {
	return &cobra.Command{
		Use: "logout", Short: "Forget the saved login (the token is not revoked on the server)", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			g, err := loadGlobal()
			if err != nil {
				return err
			}
			l := g.login()
			if l == nil {
				return errNotLoggedIn
			}
			delete(g.Logins, defaultLoginName)
			if err := saveGlobal(g); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Logged out of %s. The token still works until it is revoked (Settings -> Agent tokens, or qt admin token rm).\n", l.URL)
			if os.Getenv("CUTIE_TOKEN") != "" {
				fmt.Fprintln(cmd.ErrOrStderr(), "(CUTIE_TOKEN is still set in this environment)")
			}
			return nil
		},
	}
}

func authStatusCmd() *cobra.Command {
	return &cobra.Command{
		Use: "status", SuggestFor: []string{"get"}, Short: "Show the login and who the server says you are: URL, principal, workspace, scope, default project and the masked token", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			g, err := loadGlobal()
			if err != nil {
				return err
			}
			l := login{}
			if s := g.login(); s != nil {
				l = *s
			}
			var notes []string
			if v := os.Getenv("CUTIE_URL"); v != "" {
				l.URL, notes = v, append(notes, "url from CUTIE_URL")
			}
			if v := os.Getenv("CUTIE_TOKEN"); v != "" {
				l.Token, notes = v, append(notes, "token from CUTIE_TOKEN")
			}
			if l.URL == "" || l.Token == "" {
				return errNotLoggedIn
			}
			var who me
			callErr := client.New(l.URL, l.Token).Do(context.Background(), "GET", "/v1/me", nil, &who)
			if asJSON {
				out := map[string]string{"url": l.URL, "token": client.MaskToken(l.Token)}
				for k, v := range map[string]string{"principal": who.Principal, "workspace": who.Workspace, "scope": who.Scope, "project": l.Project} {
					if v != "" {
						out[k] = v
					}
				}
				b, _ := json.Marshal(out)
				fmt.Fprintln(cmd.OutOrStdout(), string(b))
			} else {
				tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
				row := func(k, v string) {
					if v != "" {
						fmt.Fprintf(tw, "%s\t%s\n", k, v)
					}
				}
				row("url", l.URL)
				row("principal", who.Principal)
				row("workspace", who.Workspace)
				row("scope", who.Scope)
				row("project", l.Project)
				row("token", client.MaskToken(l.Token))
				tw.Flush()
			}
			if len(notes) > 0 {
				fmt.Fprintf(cmd.ErrOrStderr(), "(%s)\n", strings.Join(notes, "; "))
			}
			if callErr != nil {
				return fmt.Errorf("checking the login: %w", callErr)
			}
			return nil
		},
	}
}
