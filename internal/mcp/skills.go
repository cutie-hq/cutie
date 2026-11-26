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
	"Before calling, pick the target skills directory with the user: ask which harness(s) will load them (Claude Code, OpenCode, etc.; you may be running in one) and install into that harness's skills directory — .claude/skills is read by Claude Code and OpenCode both; OpenCode's own default is .opencode/skills in a repo, ~/.config/opencode/skills for the user; a harness not named here reads skills wherever its docs say. " +
	"Then pass, for each skill already in the chosen directory, its name and the qt_skill_hash from its SKILL.md metadata: a skill current in another directory is still new here. " +
	"Call without names first: that returns each skill's state and the install procedure (`how`); naming one skill returns its files. Follow the `how`."

// skillsHow is the install procedure. It travels in the planning result
// (no file blocks), so an agent asked in plain words follows the same steps
// as the prompt, and sees them before any file content.
func skillsHow(version string) string {
	return `Install these as files the user owns, in the target directory (one subdirectory per skill).
Files are not in this result: for each new, update or merge skill, call get_skills with names = [that skill] (and its installed entry as sent here). That result carries the skill's files, each as its own text block whose first line is "==> <skill>/<path> <==".
If the qt CLI is installed, prefer it for new and update skills: qt skill install <names> writes them byte for byte into the git root's .claude/skills (a repo install); add --user for ~/.claude/skills, or --dir <path> for any other skills directory. It must write into the directory you chose. qt carries its own copy of the skills, which can differ from this server's (this server is ` + version + `; qt --version): afterwards call get_skills again with the new stamps, and follow the state of any skill it still lists (update: write that skill's get_skills files over it; newer: leave it). Merge skills always go through get_skills files.
Where to install is the user's call: ask which harness(s) will load these skills (Claude Code, OpenCode, etc.; you may be running in one) and install into that harness's skills directory — .claude/skills is read by Claude Code and OpenCode both; OpenCode's own default is .opencode/skills in a repo, ~/.config/opencode/skills for the user; a harness not named here reads skills wherever its docs say. A harness's own directory wins over a shared one for the same skill, so when more than one harness works in this repo, pick one directory all of them read (.claude/skills today) rather than one each. The check is per directory: a skill current in one is still new in another; read stamps only from the directory you are installing into.
- new, update: write each file exactly as given, without its header line: byte for byte, no reformatting, no whitespace or final-newline changes. The metadata stamp in SKILL.md lets quick-ticket detect edits later.
- outdated: call get_skills with names = [that skill] and files = every file in its directory (path -> content).
- merge: the team edited this skill. Show the user how their copy differs from the new files, merge their edits into the new files (team edits usually sit under the "customise here" sections), keep the new SKILL.md's metadata stamp lines exactly, confirm with the user, then write.
- newer: leave it alone; a newer quick-ticket installed it.
Repo install with any skill new: tailor the "customise here" sections for this team. Read describe_workspace (statuses, labels, projects) and the repo's instruction file (CLAUDE.md, AGENTS.md) and README, then draft qt-commander's Team rules (which statuses run which stage skill, when QA runs (which label marks UI-visible changes; QA runs after review, and on a board without a QA status it runs in the review status, so don't ask the team to add one), the merge request convention, the worktree setup command, and the models and efforts for each worker, one value per agent when the team's workers run on more than one (Claude Code, OpenCode): propose the defaults and ask which the team wants) and quick-ticket's Labels section. Worktree setup is the command that makes a fresh worktree of this repo ready to work in (gitignored dependencies, generated files): look for an existing setup script or a documented bootstrap command and propose it; if there is none, ask whether a fresh worktree needs setup and offer to draft a script at the repo root (idempotent, quiet on success, safe to rerun in an existing worktree), else write none. When the workspace has several projects, ask which one this repo's tickets go in, say so in quick-ticket's Labels section, and if the qt CLI is installed run qt config set project <PREFIX> in the repo so its commands default to it. Active column defaults to the board's first active status with no stage skill (e.g. in_progress), where tickets sit while being implemented; keep that default unless the team says otherwise. Awaiting merge is the board's active status, if any, where closed-out tickets wait for their merge request to merge (e.g. merging; no stage skill runs it) and a post-merge CI job running qt done --merged completes them: name it when the board has one, else none. Ask only what you can't read, confirm, write, and suggest committing the skills.
Finish by reporting what was installed, updated, merged and left alone.`
}

// skillFilesHow travels with one skill's files. The full procedure came with
// the planning call; this only says how to write the blocks.
const skillFilesHow = `Write each file block below into <target>/<skill>/<path> exactly as given, without its "==> <skill>/<path> <==" header line: byte for byte, no reformatting, no whitespace or final-newline changes (merge: merge the team's edits first, as the planning how says).
If your client saved this result to a file, extract the file blocks from that file with a script (each block's first line is its "==> <skill>/<path> <==" header); don't retype them.
Then carry on with the planning call's how; if you haven't made one, call get_skills without names first: it has the install procedure.`

// skillsNoopHow answers a planning call with nothing to do (T-88). {} left
// an agent that had run the install-skills prompt with no guidance at all;
// this says the check is per directory and how to install elsewhere.
const skillsNoopHow = `Nothing to do: every skill is current in the target directory. This check is per directory, so a skill current here is still new in another. To install for another harness or into another directory, ask the user for that harness's skills directory (OpenCode's, say: .opencode/skills in a repo, ~/.config/opencode/skills for the user), read the qt_skill_hash stamps there, and call get_skills again with them.`

type skillsIn struct {
	Names     []string         `json:"names,omitempty" jsonschema:"skills to check (default: all); exactly one name also returns that skill's files"`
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

// skillsResult decides each requested skill's state and, when exactly one
// skill is asked for, renders its files to write. Current skills (and edited
// ones with nothing new upstream) are omitted. Files come one skill per call,
// so the planning call (states and how) is small enough to be read in full.
// A skill's files result may exceed a client's inline limit and be saved to
// a file; the agent has the procedure by then.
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
	withFiles := len(names) == 1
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
			if withFiles {
				files[name] = out
			}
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
// returns a JSON summary, plus, for a one-skill call, one raw text block per
// file: JSON-escaped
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
			// Nothing to do still carries a how: {} left an agent that had
			// run the install-skills prompt with no guidance (T-88).
			head := map[string]any{"how": skillsNoopHow}
			if len(states) > 0 {
				head["skills"] = states
				head["how"] = skillsHow(Version)
				if len(files) > 0 {
					head["how"] = skillFilesHow
				}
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
					if files[st.Name] == nil {
						break
					}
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
			Description: "repo (the skills directory of a harness working in this repo, committed for the team: the harness's own, e.g. OpenCode's .opencode/skills, or shared .claude/skills, which Claude Code and OpenCode both read) or global (my harness's user skills directory, e.g. ~/.claude/skills or ~/.config/opencode/skills); asked if omitted",
		}},
	}, func(_ context.Context, req *sdk.GetPromptRequest) (*sdk.GetPromptResult, error) {
		text := "Install or upgrade the quick-ticket agent skills. "
		switch scope := req.Params.Arguments["scope"]; scope {
		case "":
			text += "First ask me whether to install them in this repo (committed for the team) or globally, and which harness(s) will load them (Claude Code, OpenCode, etc.): each harness reads its own skills directory (OpenCode's: .opencode/skills in a repo, ~/.config/opencode/skills globally), and .claude/skills is shared — Claude Code and OpenCode both read it — so pick that when more than one harness works here; one directory or the other, never both. "
		case "repo":
			text += "Install them in this repo, committed for the team, in the skills directory of the harness(s) that work here: .claude/skills is shared (Claude Code and OpenCode both read it); a harness's own directory (OpenCode's is .opencode/skills) wins over it for the same skill, so one or the other, never both; a harness not named here, wherever its docs say. "
		case "global":
			text += "Install them globally, in my user skills directory for my harness: ~/.claude/skills is shared (Claude Code and OpenCode both read it), and OpenCode's own is ~/.config/opencode/skills. "
		default:
			return nil, fmt.Errorf("scope must be repo or global, not %q", scope)
		}
		text += "Then read the qt_skill_hash stamps of any skills already in the chosen directory, call get_skills with them, and follow its how."
		return &sdk.GetPromptResult{
			Description: "Install quick-ticket's agent skills",
			Messages:    []*sdk.PromptMessage{{Role: "user", Content: &sdk.TextContent{Text: text}}},
		}, nil
	})
}
