package mcp

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/extensions/skills"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"go.yaml.in/yaml/v3"

	embedded "github.com/brendanstennett/quick-ticket/skills"
)

// The agent skills are served from the binary's embedded copy over the MCP
// Skills extension (SEP-2640): skills/list and skills/get describe each
// skill, and every file in its directory is a resource at
// skill://<name>/<path>. Digests are sha256 of the exact embedded bytes:
// nothing is stamped or rendered per request, so a commit always serves the
// same digests, and a host re-asks approval only when a file really changed.

// skillLimits bounds each skill to what Claude Code accepts (400 KB, and
// 100 KB per text file, which the catalog test checks).
var skillLimits = skills.Limits{MaxResourcesPerSkill: 512, MaxTotalSize: 400 << 10}

// skillFile is one served file.
type skillFile struct {
	uri, mime, text string
}

type skillCatalog struct {
	skills []*skills.Skill
	files  []skillFile
}

// catalog is built once from the embedded skills.
var catalog = sync.OnceValues(func() (*skillCatalog, error) { return buildCatalog(embedded.FS) })

// buildCatalog makes one skill per top-level directory with a SKILL.md, in
// name order, listing every file in it.
func buildCatalog(src fs.FS) (*skillCatalog, error) {
	dirs, err := fs.ReadDir(src, ".")
	if err != nil {
		return nil, err
	}
	c := &skillCatalog{}
	for _, d := range dirs {
		if !d.IsDir() {
			continue
		}
		name := d.Name()
		md, err := fs.ReadFile(src, name+"/SKILL.md")
		if err != nil {
			continue
		}
		front, err := frontmatter(md)
		if err != nil {
			return nil, fmt.Errorf("skill %s: %w", name, err)
		}
		var paths []string
		if err := fs.WalkDir(src, name, func(p string, e fs.DirEntry, err error) error {
			if err == nil && !e.IsDir() {
				paths = append(paths, p)
			}
			return err
		}); err != nil {
			return nil, err
		}
		slices.Sort(paths)
		var res []*skills.Resource
		for _, p := range paths {
			b, err := fs.ReadFile(src, p)
			if err != nil {
				return nil, err
			}
			uri := "skill://" + p
			res = append(res, &skills.Resource{URI: uri, Digest: fmt.Sprintf("sha256:%x", sha256.Sum256(b)), Size: int64(len(b))})
			c.files = append(c.files, skillFile{uri: uri, mime: mimeOf(p), text: string(b)})
		}
		c.skills = append(c.skills, &skills.Skill{
			URI:         "skill://" + name + "/SKILL.md",
			Frontmatter: front,
			Resources:   skills.StaticResources(res...),
		})
	}
	// Validate once here rather than on the first request.
	if err := skills.Add(sdk.NewServer(&sdk.Implementation{Name: "check"}, nil), c.skills, &skills.ServerOptions{Limits: skillLimits}); err != nil {
		return nil, err
	}
	return c, nil
}

// frontmatter parses SKILL.md's YAML frontmatter as the host will.
func frontmatter(md []byte) (skills.Frontmatter, error) {
	rest, ok := bytes.CutPrefix(md, []byte("---\n"))
	end := bytes.Index(rest, []byte("\n---\n"))
	if !ok || end < 0 {
		return nil, fmt.Errorf("SKILL.md has no frontmatter")
	}
	var f map[string]any
	if err := yaml.Unmarshal(rest[:end], &f); err != nil {
		return nil, err
	}
	return f, nil
}

func mimeOf(p string) string {
	switch path.Ext(p) {
	case ".md":
		return "text/markdown"
	case ".sh":
		return "text/x-shellscript"
	}
	return "text/plain"
}

// addSkills serves the catalog on server.
func addSkills(server *sdk.Server) {
	c, err := catalog()
	if err != nil {
		panic(fmt.Sprintf("embedded skills: %v", err)) // a build defect; the tests catch it
	}
	for _, f := range c.files {
		// A new result per read: the SDK stamps the results it sends, and
		// a cached server serves concurrent requests.
		server.AddResource(&sdk.Resource{URI: f.uri, Name: f.uri[len("skill://"):], MIMEType: f.mime, Size: int64(len(f.text))},
			func(context.Context, *sdk.ReadResourceRequest) (*sdk.ReadResourceResult, error) {
				return &sdk.ReadResourceResult{Contents: []*sdk.ResourceContents{{URI: f.uri, MIMEType: f.mime, Text: f.text}}}, nil
			})
	}
	if err := skills.Add(server, c.skills, &skills.ServerOptions{Limits: skillLimits}); err != nil {
		panic(fmt.Sprintf("embedded skills: %v", err))
	}
}
