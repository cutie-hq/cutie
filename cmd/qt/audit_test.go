package main

import (
	"strings"
	"testing"
)

func TestAuditCLI(t *testing.T) {
	srvURL, tok := hostedEnv(t)
	dir := t.TempDir()
	qtIn(t, dir, nil, tok, "auth", "login", "--url", srvURL, "--token-stdin").ok(t, "login")
	r := qtIn(t, dir, nil, "", "audit").ok(t, "audit")
	lines := strings.Split(strings.TrimSpace(r.out), "\n")
	if len(lines) != 2 || !strings.Contains(lines[0], "qt admin  token.minted") || !strings.Contains(lines[0], "principal=root scope=admin") ||
		!strings.Contains(lines[1], "qt admin  workspace.created  acme") {
		t.Fatalf("audit:\n%s", r.out)
	}
	if r := qtIn(t, dir, nil, "", "audit", "--action", "workspace.created", "--since", "1h", "--limit", "1").ok(t, "filtered"); strings.Count(r.out, "\n") != 1 || r.err != "" {
		t.Fatalf("filtered: %q %q", r.out, r.err)
	}
	if r := qtIn(t, dir, nil, "", "audit", "--limit", "1").ok(t, "paged"); !strings.Contains(r.err, "(more: --cursor ") {
		t.Fatalf("paged: %q", r.err)
	}
}
