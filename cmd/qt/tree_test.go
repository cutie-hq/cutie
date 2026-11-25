package main

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"io"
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
		{"skill ls", "qt skill ls"},
		{"mcp", "qt mcp"},
		{"mcp setup claude opencode", "qt mcp setup"},
		{"admin workspace ls", "qt admin workspace ls"},
		{"admin workspace add w", "qt admin workspace add"},
		{"admin token ls w", "qt admin token ls"},
		{"admin token add w p", "qt admin token add"},
		{"admin token rm w id", "qt admin token rm"},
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
	qtIn(t, dir, nil, "", "admin", "token", "rm", "w", tok.Info.ID, "--data", data).ok(t, "token rm")
	if r := qtIn(t, dir, nil, "", "admin", "token", "ls", "w", "--data", data).ok(t, "token ls"); !strings.Contains(r.out, `"revoked`) {
		t.Fatalf("token ls after rm: %s", r.out)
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
