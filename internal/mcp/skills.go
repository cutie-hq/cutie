package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"log/slog"
	"runtime/debug"
	"slices"
	"strings"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/brendanstennett/quick-ticket/internal/api"
	"github.com/brendanstennett/quick-ticket/internal/model"
	"github.com/brendanstennett/quick-ticket/internal/skills"
	embedded "github.com/brendanstennett/quick-ticket/skills"
)

// Agent skills are served from the binary's embedded copy, rendered exactly
// as `qt skill install` writes them, so edit detection, upgrades and
// `qt skill diff` work the same however a skill was installed.

const getSkillsDesc = "Get quick-ticket's agent skills to install or upgrade as local files. " +
	"Before calling, pick the target skills directory (ask the user: this repo's .claude/skills, committed for the team, or their own user skills directory) " +
	"and pass, for each skill already there, its name and the qt_skill_hash from its SKILL.md metadata. Follow the `how` in the result."

// skillsHow is the install procedure. It travels in the get_skills result,
// so an agent asked in plain words follows the same steps as the prompt.
const skillsHow = `Install these as files the user owns, in the target directory (one subdirectory per skill).
After this JSON, each file follows as its own text block whose first line is "==> <skill>/<path> <==".
- new, update: write each file exactly as given, without its header line: byte for byte, no reformatting, no whitespace or final-newline changes. The metadata stamp in SKILL.md lets quick-ticket detect edits later.
- outdated: call get_skills again for that skill, with files = every file in its directory (path -> content).
- merge: the team edited this skill. Show the user how their copy differs from the new files, merge their edits into the new files (team edits usually sit under the "customise here" sections), keep the new SKILL.md's metadata stamp lines exactly, confirm with the user, then write.
- newer: leave it alone; a newer quick-ticket installed it.
Repo install with any skill new: tailor the "customise here" sections for this team. Read describe_workspace (statuses, labels, projects) and the repo's instruction file (CLAUDE.md, AGENTS.md) and README, then draft qt-commander's Team rules (which statuses run which stage skill, when QA runs (which label marks UI-visible changes; QA runs after review, and on a board without a QA status it runs in the review status, so don't ask the team to add one), the merge request convention, the worktree setup command, and the models and efforts for each worker, one value per agent when the team's workers run on more than one (Claude Code, OpenCode): propose the defaults and ask which the team wants) and quick-ticket's Labels section. Worktree setup is the command that makes a fresh worktree of this repo ready to work in (gitignored dependencies, generated files): look for an existing setup script or a documented bootstrap command and propose it; if there is none, ask whether a fresh worktree needs setup and offer to draft a script at the repo root (idempotent, quiet on success, safe to rerun in an existing worktree), else write none. When the workspace has several projects, ask which one this repo's tickets go in, say so in quick-ticket's Labels section, and if the qt CLI is installed run qt config set project <PREFIX> in the repo so its commands default to it. Active column defaults to the board's first active status with no stage skill (e.g. in_progress), where tickets sit while being implemented; keep that default unless the team says otherwise. Ask only what you can't read, confirm, write, and suggest committing the skills.
Finish by reporting what was installed, updated, merged and left alone.`

type skillsIn struct {
	Names     []string         `json:"names,omitempty" jsonschema:"skills to get (default: all)"`
	Installed []installedSkill `json:"installed,omitempty" jsonschema:"skills already in the target directory"`
}

type installedSkill struct {
	Name  string            `json:"name"`
	Hash  string            `json:"hash,omitempty" jsonschema:"qt_skill_hash from its SKILL.md metadata (omit if it has none)"`
	Files map[string]string `json:"files,omitempty" jsonschema:"path -> content of every file in the skill's directory; send only when a result says outdated"`
}

type skillState struct {
	Name  string   `json:"name"`
	State string   `json:"state"`
	Files []string `json:"files,omitempty"`
}

// Limits on what an agent may send back for a state check.
const (
	maxSkillFiles = 64
	maxSkillBytes = 1 << 20
)

// skillsResult decides each requested skill's state and renders the files
// to write. Current skills (and edited ones with nothing new upstream) are
// omitted.
func skillsResult(in skillsIn, version string) ([]skillState, map[string]map[string][]byte, error) {
	all, err := skills.List(embedded.FS)
	if err != nil {
		return nil, nil, err
	}
	known := make([]string, 0, len(all))
	for _, s := range all {
		known = append(known, s.Name)
	}
	// Each name once, and only known names: repeats would render the same
	// skill again (an unbounded response for a tiny request). Rejecting an
	// unknown name as soon as it's seen keeps names no longer than known.
	names := known
	if len(in.Names) > 0 {
		names = nil
		for _, n := range in.Names {
			if !slices.Contains(known, n) {
				return nil, nil, model.Invalid("no skill named %q", n).WithHint(fmt.Sprintf("skills: %v", known))
			}
			if !slices.Contains(names, n) {
				names = append(names, n)
			}
		}
	}
	installed := map[string]installedSkill{}
	for _, s := range in.Installed {
		installed[s.Name] = s
	}
	var states []skillState
	files := map[string]map[string][]byte{}
	for _, name := range names {
		state, err := skillStateOf(name, installed[name], version)
		if err != nil {
			return nil, nil, err
		}
		if state == "" {
			continue
		}
		st := skillState{Name: name, State: state}
		if state == "new" || state == "update" || state == "merge" {
			out, err := skills.Render(embedded.FS, name, version)
			if err != nil {
				return nil, nil, err
			}
			files[name] = out
			for f := range out {
				st.Files = append(st.Files, f)
			}
			slices.Sort(st.Files)
		}
		states = append(states, st)
	}
	return states, files, nil
}

// skillStateOf is "" for a skill with nothing to do.
func skillStateOf(name string, inst installedSkill, version string) (string, error) {
	if inst.Name == "" {
		return "new", nil
	}
	if inst.Files == nil {
		h, err := skills.Hash(embedded.FS, name)
		if err != nil {
			return "", err
		}
		if inst.Hash == h {
			return "", nil
		}
		return "outdated", nil
	}
	if len(inst.Files) > maxSkillFiles {
		return "", model.Invalid("%s: at most %d files", name, maxSkillFiles)
	}
	local := make(map[string][]byte, len(inst.Files))
	size := 0
	for p, c := range inst.Files {
		// Keys are paths inside the skill's own directory ("SKILL.md",
		// "backends/herdr.md"). Anything else would never match and read as
		// "not installed", telling the agent to overwrite the team's files.
		if !fs.ValidPath(p) || p == "." {
			return "", model.Invalid("%s: file path %q must be relative to the skill's directory, e.g. SKILL.md", name, p)
		}
		size += len(p) + len(c)
		local[p] = []byte(c)
	}
	if size > maxSkillBytes {
		return "", model.Invalid("%s: files exceed %d bytes", name, maxSkillBytes)
	}
	st, err := skills.Check(embedded.FS, name, version, local)
	if err != nil {
		return "", err
	}
	// Same precedence as skills.Install: newer, then conflicts, then the rest.
	switch {
	case st.Newer:
		return "newer", nil
	case len(st.Conflicts) > 0:
		return "merge", nil // local files where upstream would write: never overwrite them
	case !st.Installed && len(local) > 0:
		return "merge", nil // files but no SKILL.md: never write over them blind
	case !st.Installed:
		return "new", nil
	case !st.Managed:
		return "merge", nil
	case !st.Outdated:
		return "", nil // current, or edited with nothing new upstream
	case st.Modified:
		return "merge", nil
	}
	return "update", nil
}

// addSkills registers get_skills and the install-skills prompt. get_skills
// returns a JSON summary plus one raw text block per file: JSON-escaped
// skill text (newlines, quotes, and "<" as \u003c) invites an agent to
// write the escapes instead of the characters, and a skill must be copied
// verbatim.
func addSkills(server *sdk.Server) {
	sdk.AddTool(server, &sdk.Tool{Name: "get_skills", Description: getSkillsDesc, Annotations: &sdk.ToolAnnotations{ReadOnlyHint: true}},
		func(_ context.Context, _ *sdk.CallToolRequest, in skillsIn) (_ *sdk.CallToolResult, _ any, err error) {
			defer func() {
				if p := recover(); p != nil {
					slog.Error("mcp tool panic", "tool", "get_skills", "panic", p, "stack", string(debug.Stack()))
					err = fmt.Errorf("internal error in get_skills")
				}
			}()
			states, files, err := skillsResult(in, Version)
			if err != nil {
				b, _ := json.Marshal(map[string]any{"error": api.AsModelError(err)})
				return &sdk.CallToolResult{IsError: true, Content: []sdk.Content{&sdk.TextContent{Text: string(b)}}}, nil, nil
			}
			head := map[string]any{} // nothing to do: {} (never a null)
			if len(states) > 0 {
				head["skills"] = states
				head["how"] = skillsHow
			}
			var buf bytes.Buffer
			enc := json.NewEncoder(&buf)
			enc.SetEscapeHTML(false) // the how text quotes "<skill>/<path>" literally
			if err := enc.Encode(head); err != nil {
				return nil, nil, err
			}
			content := []sdk.Content{&sdk.TextContent{Text: strings.TrimSuffix(buf.String(), "\n")}}
			for _, st := range states {
				for _, f := range st.Files {
					content = append(content, &sdk.TextContent{Text: "==> " + st.Name + "/" + f + " <==\n" + string(files[st.Name][f])})
				}
			}
			return &sdk.CallToolResult{Content: content}, nil, nil
		})

	server.AddPrompt(&sdk.Prompt{
		Name:        "install-skills",
		Description: "Install or upgrade quick-ticket's agent skills (usage, commander, review, QA, pairing) as files you own, tailored to this team.",
		Arguments: []*sdk.PromptArgument{{
			Name:        "scope",
			Description: "repo (this repo's .claude/skills, committed for the team) or global (your user skills directory); asked if omitted",
		}},
	}, func(_ context.Context, req *sdk.GetPromptRequest) (*sdk.GetPromptResult, error) {
		text := "Install or upgrade the quick-ticket agent skills. "
		switch scope := req.Params.Arguments["scope"]; scope {
		case "":
			text += "First ask me whether to install them in this repo (.claude/skills at the git root, committed for the team) or globally (my user skills directory). "
		case "repo":
			text += "Install them in this repo: .claude/skills at the git root, committed for the team. "
		case "global":
			text += "Install them globally, in my user skills directory. "
		default:
			return nil, fmt.Errorf("scope must be repo or global, not %q", scope)
		}
		text += "Then read the qt_skill_hash stamps of any skills already there, call get_skills with them, and follow its how."
		return &sdk.GetPromptResult{
			Description: "Install quick-ticket's agent skills",
			Messages:    []*sdk.PromptMessage{{Role: "user", Content: &sdk.TextContent{Text: text}}},
		}, nil
	})
}
