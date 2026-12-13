package main

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"strings"
	"testing"
)

// The command tree (T-113): each path reaches its command, the old forms are
// gone and fail (never help and exit 0), and the root help reads as five
// groups.
func TestCommandTree(t *testing.T) {
	for _, c := range []struct{ args, want string }{
		{"claim", "qt claim"},
		{"get T-1", "qt get"},
		{"rm T-1", "qt rm"},
		{"comment T-1 hello", "qt comment"},
		{"comment hello", "qt comment"},
		{"comment T-1 add", "qt comment"}, // only the first arg names a subcommand
		{"comment add T-1 hello", "qt comment add"},
		{"comment rm T-1 3", "qt comment rm"},
		{"attachment add T-1 f", "qt attachment add"},
		{"attachment get T-1 1", "qt attachment get"},
		{"attachment ls T-1", "qt attachment ls"},
		{"attachment rm T-1 1", "qt attachment rm"},
		{"project ls", "qt project ls"},
		{"project add P name", "qt project add"},
		{"label ls", "qt label ls"},
		{"status ls", "qt status ls"},
		{"workspace show", "qt workspace show"},
		{"workspace stats", "qt workspace stats"},
		{"auth status", "qt auth status"},
		{"config set project T", "qt config set project"},
		{"mcp", "qt mcp"},
		{"mcp setup claude opencode", "qt mcp setup"},
		{"admin workspace ls", "qt admin workspace ls"},
		{"admin workspace add w", "qt admin workspace add"},
		{"admin token ls w", "qt admin token ls"},
		{"admin token add w p", "qt admin token add"},
		{"admin token rm w id", "qt admin token rm"},
		{"admin token rotate w id", "qt admin token rotate"},
		{"admin healthcheck", "qt admin healthcheck"},
		{"admin verify", "qt admin verify"},
	} {
		cmd, _, err := newRoot().Find(strings.Fields(c.args))
		if err != nil || cmd.CommandPath() != c.want {
			t.Errorf("qt %s: got %q, %v; want %q", c.args, cmd.CommandPath(), err, c.want)
		}
	}

	// Removed forms: an unknown command or flag, exit 1, before any board
	// is resolved. A noun's unknown verb would otherwise print help and
	// exit 0, so a script calling it would seem to succeed.
	for _, c := range []struct{ args, want string }{
		{"attach T-1 f", `unknown command "attach" for "qt"`},
		{"projects", `unknown command "projects" for "qt"`},
		{"healthcheck", `unknown command "healthcheck" for "qt"` + "\n\nDid you mean this?\n\tadmin\n"},
		{"me", "\n\tauth\n"}, // among close names like get and ls
		{"vocab", "Did you mean this?\n\tworkspace\n"},
		{"rm T-1 --comment 1", "unknown flag: --comment"},
		{"admin create-token w p", `unknown command "create-token" for "qt admin"`},
		{"attachment T-1 1", `unknown command "T-1" for "qt attachment"`},
		{"auth get", `unknown command "get" for "qt auth"`},
		{"mcp serve", `unknown command "serve" for "qt mcp"`},
	} {
		root := newRoot()
		root.SetArgs(strings.Fields(c.args))
		root.SetOut(io.Discard)
		root.SetErr(io.Discard)
		if err := root.Execute(); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("qt %s: %v, want %q", c.args, err, c.want)
		}
	}

	root := newRoot()
	var out bytes.Buffer
	root.SetArgs([]string{"--help"})
	root.SetOut(&out)
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`(?s)\nTicket work:\n.*\nTicket parts:\n  attachment .*\n  comment .*\nWorkspace:\n.*\nSetup:\n.*\nServer:\n  admin .*\n  serve .*\nFlags:`).MatchString(out.String()) {
		t.Errorf("root help:\n%s", out.String())
	}
	if strings.Contains(out.String(), "Additional Commands") {
		t.Errorf("a command outside the five groups:\n%s", out.String())
	}
}

// The admin nouns work on a data directory.
func TestAdminCommands(t *testing.T) {
	dir := t.TempDir()
	data := dir + "/data"
	qtIn(t, dir, nil, "", "admin", "workspace", "add", "w", "--data", data).ok(t, "workspace add")
	if r := qtIn(t, dir, nil, "", "admin", "workspace", "ls", "--data", data).ok(t, "workspace ls"); !strings.Contains(r.out, `"name": "w"`) {
		t.Fatalf("workspace ls: %s", r.out)
	}
	r := qtIn(t, dir, nil, "", "admin", "token", "add", "w", "bot", "--data", data).ok(t, "token add")
	var tok struct{ Info struct{ ID string } }
	if err := json.Unmarshal([]byte(r.out), &tok); err != nil || tok.Info.ID == "" {
		t.Fatalf("token add: %v %s", err, r.out)
	}
	if r := qtIn(t, dir, nil, "", "admin", "token", "ls", "w", "--data", data).ok(t, "token ls"); !strings.Contains(r.out, tok.Info.ID) {
		t.Fatalf("token ls: %s", r.out)
	}
	r = qtIn(t, dir, nil, "", "admin", "token", "rotate", "w", tok.Info.ID, "--data", data).ok(t, "token rotate")
	var rot struct {
		Token string
		Info  struct{ ID, Principal string }
	}
	if err := json.Unmarshal([]byte(r.out), &rot); err != nil || !strings.HasPrefix(rot.Token, "cutie_") || rot.Info.ID == tok.Info.ID || rot.Info.Principal != "bot" {
		t.Fatalf("token rotate: %v %s", err, r.out)
	}
	if r := qtIn(t, dir, nil, "", "admin", "token", "ls", "w", "--data", data).ok(t, "token ls"); !strings.Contains(r.out, rot.Info.ID) || strings.Count(r.out, `"revoked`) != 1 {
		t.Fatalf("token ls after rotate: %s", r.out)
	}
	qtIn(t, dir, nil, "", "admin", "token", "rm", "w", rot.Info.ID, "--data", data).ok(t, "token rm")
	if r := qtIn(t, dir, nil, "", "admin", "token", "ls", "w", "--data", data).ok(t, "token ls"); strings.Count(r.out, `"revoked`) != 2 {
		t.Fatalf("token ls after rm: %s", r.out)
	}
}

// qt admin token add --name mints a named token: its leases carry the name
// as their agent beside the holder (T-190, T-202). A bad name is refused.
func TestAdminTokenName(t *testing.T) {
	dir := t.TempDir()
	data := dir + "/data"
	admin := func(args ...string) result {
		return qtIn(t, dir, nil, "", append(append([]string{"admin"}, args...), "--data", data)...)
	}
	admin("workspace", "add", "w").ok(t, "workspace add")
	var root struct{ Token string }
	if err := json.Unmarshal([]byte(admin("token", "add", "w", "root", "--scope", "admin").ok(t, "token add root").out), &root); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{strings.Repeat("x", 65), "fi\x07zz"} {
		if r := admin("token", "add", "w", "anna", "--name", bad); r.code == 0 || !strings.Contains(r.err, "token name") {
			t.Fatalf("--name %q: code %d %s", bad, r.code, r.err)
		}
	}
	var anna struct {
		Token string
		Info  struct{ Principal, Name, Owner string }
	}
	if err := json.Unmarshal([]byte(admin("token", "add", "w", "anna", "--name", "fizz").ok(t, "token add anna").out), &anna); err != nil {
		t.Fatal(err)
	}
	if anna.Info.Principal != "anna" || anna.Info.Name != "fizz" || anna.Info.Owner != "" {
		t.Fatalf("token add --name: %+v", anna.Info)
	}

	srv := startServe(t, data)
	srv.waitReady(t)
	apiCall(t, srv, root.Token, "POST", "/v1/projects", `{"prefix":"T","name":"Main"}`, 201)
	apiCall(t, srv, root.Token, "POST", "/v1/tickets", `{"title":"for fizz","status":"todo"}`, 201)
	req, _ := http.NewRequest("POST", "http://"+srv.addr+"/v1/claim", strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Bearer "+anna.Token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var claimed struct {
		Ticket struct {
			Lease struct{ Holder, Agent string }
		}
	}
	body, _ := io.ReadAll(resp.Body)
	if err := json.Unmarshal(body, &claimed); err != nil || resp.StatusCode != 200 {
		t.Fatalf("claim = %d %s", resp.StatusCode, body)
	}
	if l := claimed.Ticket.Lease; l.Holder != "anna" || l.Agent != "fizz" {
		t.Fatalf("lease = %+v, want holder anna, agent fizz: %s", l, body)
	}
}

// qt admin invite runs alongside a live server, as an operator bootstraps
// SSO from the server (T-120).
func TestAdminInvite(t *testing.T) {
	dir := t.TempDir()
	data := dir + "/data"
	admin := func(args ...string) result {
		return qtIn(t, dir, nil, "", append(append([]string{"admin"}, args...), "--data", data)...)
	}
	admin("workspace", "add", "w").ok(t, "workspace add")
	var root struct{ Token string }
	if err := json.Unmarshal([]byte(admin("token", "add", "w", "root", "--scope", "admin").ok(t, "token add").out), &root); err != nil {
		t.Fatal(err)
	}
	srv := startServe(t, data)
	srv.waitReady(t)

	// The default principal is the email's local part; a reserved one points at --principal.
	if r := admin("invite", "add", "w", "me@example.com"); r.code == 0 || !strings.Contains(r.err, "--principal") {
		t.Fatalf("reserved default principal: code %d %s", r.code, r.err)
	}
	if r := admin("invite", "add", "w", "alice@example.com", "--scope", "admin"); r.code != 0 {
		t.Fatalf("invite add alice: %s", r.err)
	}
	if r := admin("invite", "add", "w", "ALICE@example.com"); r.code == 0 || !strings.Contains(r.err, "already invited") {
		t.Fatalf("duplicate invite: code %d %s", r.code, r.err)
	}
	r := admin("invite", "add", "w", "bob@example.com", "--principal", "robert").ok(t, "invite add bob")
	var bob struct{ ID, Principal, Scope string }
	if err := json.Unmarshal([]byte(r.out), &bob); err != nil || bob.Principal != "robert" || bob.Scope != "write" {
		t.Fatalf("invite add bob: %v %s", err, r.out)
	}
	if r := admin("invite", "ls", "w").ok(t, "invite ls"); !strings.Contains(r.out, `"principal": "alice"`) || !strings.Contains(r.out, `"scope": "admin"`) || !strings.Contains(r.out, bob.ID) {
		t.Fatalf("invite ls: %s", r.out)
	}
	// The running server lists them: the CLI and /v1/identities are one table.
	req, _ := http.NewRequest("GET", "http://"+srv.addr+"/v1/identities", nil)
	req.Header.Set("Authorization", "Bearer "+root.Token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	listed, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(string(listed), `"alice@example.com"`) || !strings.Contains(string(listed), bob.ID) {
		t.Fatalf("GET /v1/identities = %d %s", resp.StatusCode, listed)
	}

	// rm by email and by id; it revokes tokens acting as the person.
	admin("token", "add", "w", "robert").ok(t, "token add robert")
	admin("invite", "rm", "w", "Bob@example.com").ok(t, "invite rm by email")
	if r := admin("token", "ls", "w").ok(t, "token ls"); !strings.Contains(r.out, `"principal": "robert"`) || strings.Count(r.out, `"revoked`) != 1 {
		t.Fatalf("token ls after invite rm: %s", r.out)
	}
	ids := admin("invite", "ls", "w").ok(t, "invite ls").out
	var alice []struct{ ID, Principal string }
	if err := json.Unmarshal([]byte(ids), &alice); err != nil || len(alice) != 1 || alice[0].Principal != "alice" {
		t.Fatalf("invite ls after rm: %v %s", err, ids)
	}
	admin("invite", "rm", "w", alice[0].ID).ok(t, "invite rm by id")
	if r := admin("invite", "rm", "w", "nobody@example.com"); r.code == 0 || !strings.Contains(r.err, "no invite") {
		t.Fatalf("rm unknown: code %d %s", r.code, r.err)
	}

	// A former member's principal is refused, as on the web.
	apiCall(t, srv, root.Token, "POST", "/v1/members", `{"principal":"carol"}`, 0)
	apiCall(t, srv, root.Token, "DELETE", "/v1/members/carol", "", 200)
	if r := admin("invite", "add", "w", "carol@example.com"); r.code == 0 || !strings.Contains(r.err, "former member") {
		t.Fatalf("former member invite: code %d %s", r.code, r.err)
	}
	if r := admin("invite", "bogus"); r.code != 1 {
		t.Fatalf("unknown subcommand: code %d", r.code)
	}
}

// Admin commands refuse a system.db at another schema rather than open or
// migrate it.
func TestAdminRefusesOtherSchema(t *testing.T) {
	dir := t.TempDir()
	data := dir + "/data"
	qtIn(t, dir, nil, "", "admin", "workspace", "add", "w", "--data", data).ok(t, "workspace add")
	db, err := sql.Open("sqlite3", "file:"+data+"/system.db")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`PRAGMA user_version = 9999`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	for _, args := range [][]string{{"workspace", "ls"}, {"workspace", "add", "x"}} {
		r := qtIn(t, dir, nil, "", append(append([]string{"admin"}, args...), "--data", data)...)
		if r.code == 0 || !strings.Contains(r.err, "is at schema 9999") {
			t.Fatalf("admin %v: code %d, stderr %s", args, r.code, r.err)
		}
	}
}
