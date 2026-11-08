// Package skills embeds the agent skills that `qt skill` installs. Each
// subdirectory is one skill: a SKILL.md (Agent Skills format: frontmatter
// with name and description) plus any helper files. Installed copies belong
// to the user; see internal/skills for how edits are detected and preserved.
package skills

import "embed"

// FS holds every skill directory. The pattern also matches this file; the
// installer only looks at directories.
//
//go:embed all:*
var FS embed.FS
