package mcp

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	embedded "github.com/cutie-hq/cutie/skills"
)

// The catalog is a pure function of the embedded bytes: every file of every
// skill directory, digested as served, within what hosts accept. Two builds
// of one commit embed the same bytes, so they serve the same digests.
func TestSkillCatalog(t *testing.T) {
	c, err := buildCatalog(embedded.FS)
	if err != nil {
		t.Fatal(err)
	}
	again, _ := buildCatalog(embedded.FS)
	if !reflect.DeepEqual(c, again) {
		t.Fatal("two catalogs of the same files differ")
	}
	if len(c.skills) == 0 || len(c.skills) > 100 {
		t.Fatalf("%d skills; hosts show at most 100", len(c.skills))
	}
	served := map[string]bool{}
	for _, sk := range c.skills {
		name := strings.TrimSuffix(strings.TrimPrefix(sk.URI, "skill://"), "/SKILL.md")
		if sk.Frontmatter.Name() != name || sk.Frontmatter.Description() == "" {
			t.Errorf("%s: frontmatter %v", sk.URI, sk.Frontmatter)
		}
		res, ok := sk.Resources.List()
		if !ok {
			t.Fatalf("%s: no static manifest", sk.URI)
		}
		var total int64
		for _, r := range res {
			p := strings.TrimPrefix(r.URI, "skill://")
			b, err := fs.ReadFile(embedded.FS, p)
			if err != nil {
				t.Fatalf("%s: %v", r.URI, err)
			}
			if r.Digest != fmt.Sprintf("sha256:%x", sha256.Sum256(b)) || r.Size != int64(len(b)) {
				t.Errorf("%s: manifest %s %d doesn't match the file", r.URI, r.Digest, r.Size)
			}
			if len(b) > 100<<10 || !utf8.Valid(b) {
				t.Errorf("%s: %d bytes, utf8 %v; hosts take text files up to 100 KB", r.URI, len(b), utf8.Valid(b))
			}
			total += r.Size
			served[p] = true
		}
		if total > skillLimits.MaxTotalSize {
			t.Errorf("%s: %d bytes in all; hosts take 400 KB per skill", sk.URI, total)
		}
	}
	// Every file in a skill directory is served; nothing else is.
	_ = fs.WalkDir(embedded.FS, ".", func(p string, e fs.DirEntry, err error) error {
		if err == nil && !e.IsDir() && strings.Contains(p, "/") && !served[p] {
			t.Errorf("%s is in a skill directory but not served", p)
		}
		return err
	})
}

// Built servers are cached and shared by concurrent requests, and the SDK
// stamps every result it sends, so each read of a skill file must return a
// result of its own (this fails under -race otherwise).
func TestSkillReadsConcurrently(t *testing.T) {
	server := sdk.NewServer(&sdk.Implementation{Name: "t", Version: "0"}, &sdk.ServerOptions{Capabilities: capabilities()})
	addSkills(server)
	srv := httptest.NewServer(sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return server },
		&sdk.StreamableHTTPOptions{Stateless: true, JSONResponse: true}))
	defer srv.Close()
	ctx := context.Background()
	cs, err := sdk.NewClient(&sdk.Implementation{Name: "t", Version: "0"}, nil).Connect(ctx, &sdk.StreamableClientTransport{Endpoint: srv.URL}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	if v := cs.InitializeResult().ProtocolVersion; v != "2026-07-28" {
		t.Fatalf("negotiated %s", v)
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			res, err := cs.ReadResource(ctx, &sdk.ReadResourceParams{URI: "skill://skill/SKILL.md"})
			if err != nil || len(res.Contents) != 1 || !strings.HasPrefix(res.Contents[0].Text, "---\nname: skill\n") {
				t.Errorf("read: %v %v", res, err)
			}
		})
	}
	wg.Wait()
}

// commander's scripts.sha256 lists every script in the skill with its
// digest, in sha256sum format: setup checks the local copies it writes
// against it, and commander checks them before it runs one.
func TestScriptsManifest(t *testing.T) {
	var want []string
	_ = fs.WalkDir(embedded.FS, "commander", func(p string, e fs.DirEntry, err error) error {
		if err == nil && strings.HasSuffix(p, ".sh") {
			b, _ := fs.ReadFile(embedded.FS, p)
			want = append(want, fmt.Sprintf("%x  %s\n", sha256.Sum256(b), strings.TrimPrefix(p, "commander/")))
		}
		return err
	})
	slices.Sort(want)
	got, err := fs.ReadFile(embedded.FS, "commander/scripts.sha256")
	if err != nil || string(got) != strings.Join(want, "") {
		t.Fatalf("skills/commander/scripts.sha256 is stale; write it as:\n%s", strings.Join(want, ""))
	}
}

// Skills run on anyone's machine: no paths into one user's home. The only
// home-relative paths allowed are the generic locations setup and
// commander name.
func TestSkillsHaveNoUserPaths(t *testing.T) {
	allowed := strings.NewReplacer("${XDG_DATA_HOME:-$HOME/.local/share}", "", "${CLAUDE_CONFIG_DIR:-$HOME/.claude}", "", "${CODEX_HOME:-$HOME/.codex}", "", "~/.codex", "", "~/.claude/skills/", "", "~/.config/opencode/skills/", "")
	_ = fs.WalkDir(embedded.FS, ".", func(p string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() || !strings.Contains(p, "/") {
			return err
		}
		b, _ := fs.ReadFile(embedded.FS, p)
		text := allowed.Replace(string(b))
		for _, bad := range []string{"~/", "/home/", "/Users/", "$HOME"} {
			if strings.Contains(text, bad) {
				t.Errorf("%s: contains %q; skills must not hard-code home or user paths", p, bad)
			}
		}
		return nil
	})
}

// skillLineBudget caps a shipped SKILL.md. Anthropic's skill-authoring
// guidance keeps the body under ~500 lines; past that, conditional material
// belongs in reference files the agent loads on demand. Commander runs over
// it, because parking is core to auto mode and a reference file costs a
// resource read each time it is needed.
const skillLineBudget = 650

// Every shipped SKILL.md stays within the line budget, so a growing skill
// fails CI instead of being noticed later. Reference files and scripts are
// not counted.
func TestSkillLineBudget(t *testing.T) {
	mds, _ := fs.Glob(embedded.FS, "*/SKILL.md")
	for _, p := range mds {
		md, _ := fs.ReadFile(embedded.FS, p)
		if n := len(strings.Split(strings.TrimSuffix(string(md), "\n"), "\n")); n > skillLineBudget {
			t.Errorf("%s is %d lines, over the %d-line budget: move conditional sections into reference files beside it "+
				"(for commander: Pairing, Outside comments, or Auto mode together with Parking and the liaison)", p, n, skillLineBudget)
		}
	}
}
