// Package skills embeds the agent skills that /mcp serves (internal/mcp). Each
// subdirectory is one skill: a SKILL.md (Agent Skills format: frontmatter
// with name and description) plus any helper files, served byte for byte.
// Teams tailor them in their repo's .claude/quick-ticket.md, never here.
package skills

import "embed"

// FS holds every skill directory. The pattern also matches this file; only
// directories with a SKILL.md are served.
//
//go:embed all:*
var FS embed.FS
