// Package engine holds a tenant's in-memory state, its indexes, and the
// single-writer command loop. Memory is a projection; the store is the truth.
package engine

import (
	"container/heap"
	"encoding/json"
	"sort"
	"strings"

	"github.com/RoaringBitmap/roaring/v2"

	"github.com/cutie-hq/cutie/internal/model"
)

// Settings are per-workspace knobs.
type Settings struct {
	StrictLabels  bool   `json:"strict_labels"`
	ReadyStatusID uint16 `json:"ready_status_id"`
}

// Snapshot is everything needed to build State; produced by the store on load.
type Snapshot struct {
	Projects      []model.Project // by id; a fresh workspace has none
	Tickets       []*model.Ticket
	Leases        map[uint32]*model.Lease
	Labels        []string // index = label id; [0] unused
	Statuses      []model.Status
	Settings      Settings
	LastSeq       uint64
	NextCommentID uint64
	// NextTicket is the next ticket number to issue. Ids are never reused,
	// so it can exceed the highest live ticket after a delete.
	NextTicket uint32
	// CommentOwners maps comment id (the index) to its ticket and author;
	// N = 0 = deleted. Verify compares comment rows directly, so it stays out
	// of the JSON.
	CommentOwners []CommentOwner `json:"-"`
	// Attachments are each ticket's live attachments (by ticket number),
	// oldest first. NextAttachmentID is the next id to issue; ids are
	// never reused.
	Attachments      map[uint32][]model.Attachment `json:",omitempty"`
	NextAttachmentID uint64
	// Members are everyone who has joined the workspace, sorted by
	// principal; Current is false for former members.
	Members []Member `json:",omitempty"`
	// Agents are every agent identity's avatar, sorted (T-191).
	Agents []AgentAvatar `json:",omitempty"`
	// Outcomes are the live outcome comments, by id (T-203): who posted
	// each, as which agent, when, and whether it passed.
	Outcomes []Outcome `json:",omitempty"`
	// Hooks are the outbound webhooks' event-sourced configuration, by id.
	// Their secrets and delivery status are side tables, not projections
	// of events, so verify never compares them.
	Hooks       []Hook                `json:",omitempty"`
	HookSecrets map[string]HookSecret `json:"-"`
	HookStatus  map[string]HookStatus `json:"-"`
}

// MarshalJSON is the form `qt admin verify` and the store tests compare a
// loaded snapshot against a replayed one in. It is never sent on the wire,
// so it keeps each attachment's stored object, which model.Attachment
// leaves out of its JSON: a projection whose object differs from the
// event log fails the comparison.
func (s *Snapshot) MarshalJSON() ([]byte, error) {
	type plain Snapshot
	type attachment struct {
		model.Attachment
		Object string `json:"object"` // shadows the embedded json:"-" field
	}
	out := struct {
		*plain
		Attachments map[uint32][]attachment `json:",omitempty"`
	}{plain: (*plain)(s)}
	if len(s.Attachments) > 0 {
		out.Attachments = make(map[uint32][]attachment, len(s.Attachments))
		for n, as := range s.Attachments {
			list := make([]attachment, len(as))
			for i, a := range as {
				list[i] = attachment{a, a.Object}
			}
			out.Attachments[n] = list
		}
	}
	return json.Marshal(out)
}

// CommentOwner is a live comment's ticket and author (the principal that
// added it), which decide who may delete it.
type CommentOwner struct {
	N      uint32
	Author string
}

// commentRef is one entry of the dense comment index: the comment's ticket
// (0 = deleted) and its author as an interned principal id.
type commentRef struct{ n, author uint32 }

// State is a tenant's materialised view plus indexes. All access goes
// through Tenant, which serialises writers and lets readers share an RLock.
type State struct {
	tickets []*model.Ticket // index = n; [0] nil

	// projects is indexed by project id ([0] and deleted ids nil). Entries
	// are replaced, never mutated, so a batch may hold them after unlock.
	projects        []*model.Project
	projectByPrefix map[string]uint16
	nums            [][]uint32 // [project id][num] = n (0 = none or deleted)

	statuses     map[uint16]model.Status
	order        []uint16 // status ids sorted by (category, position, id)
	statusByName map[string]uint16

	labelNames  []string // index = id; [0] = ""
	labelByName map[string]uint32
	labelsByKey map[string][]uint32

	leases   map[uint32]*model.Lease
	leaseExp leaseHeap

	settings    Settings
	seq         uint64
	nextComment uint64
	nextTicket  uint32       // next ticket number; never reused (see Snapshot.NextTicket)
	commentOwr  []commentRef // index = comment id
	// principals interns comment authors for commentOwr; [0] = "". Names
	// are only ever appended, so a rolled-back intern is harmless.
	principals  []string
	principalID map[string]uint32

	// attach is each ticket's attachments, oldest first. A slice is never
	// mutated in place (replaced whole), so undo restores the old one.
	attach     map[uint32][]model.Attachment
	nextAttach uint64

	// members maps a principal to whether it is a current (true) or
	// former (false) member; absent = never a member.
	members map[string]bool

	// agents is each agent identity's avatar; avatarUse counts how many
	// identities have each one (T-191).
	agents    map[AgentKey]uint8
	avatarUse [Avatars]uint32

	// outcomes are the outcome comments ever added, in id order (T-203);
	// commentOwr says which are still live and who wrote them.
	outcomes []outcomeRef

	// hooks are the outbound webhooks (entries replaced, never mutated);
	// hookSecret and hookStatus are their non-event side state.
	hooks      map[string]*Hook
	hookSecret map[string]HookSecret
	hookStatus map[string]HookStatus

	all        *roaring.Bitmap
	byStatus   map[uint16]*roaring.Bitmap
	byCat      [4]*roaring.Bitmap
	byProject  map[uint16]*roaring.Bitmap
	byPrio     [model.MaxPriority + 1]*roaring.Bitmap
	byLabel    map[uint32]*roaring.Bitmap
	byAssignee map[string]*roaring.Bitmap // "" = unassigned
	byReporter map[string]*roaring.Bitmap
	leased     *roaring.Bitmap
	depsOpen   *roaring.Bitmap // tickets with ≥1 unsatisfied dependency
	kidsOpen   *roaring.Bitmap // tickets with ≥1 unsatisfied child (containers)

	openDeps []int32    // index = n
	openKids []int32    // index = n: children not yet satisfied
	unblocks [][]uint32 // index = n: tickets that depend on n (sorted)
	children [][]uint32 // index = n: tickets whose parent is n (sorted)
}

// DefaultStatuses seeds a new workspace.
func DefaultStatuses() []model.Status {
	return []model.Status{
		{ID: 1, Name: "backlog", Category: model.Todo, Position: 0},
		{ID: 2, Name: "todo", Category: model.Todo, Position: 1},
		{ID: 3, Name: "in_progress", Category: model.Active, Position: 0},
		{ID: 4, Name: "in_review", Category: model.Active, Position: 1},
		{ID: 5, Name: "done", Category: model.Done, Position: 0},
		{ID: 6, Name: "cancelled", Category: model.Cancelled, Position: 0},
	}
}

// NewSnapshot is the initial snapshot for a freshly created workspace. It has
// no projects: an admin creates the first, choosing its prefix.
func NewSnapshot() *Snapshot {
	return &Snapshot{
		Labels:        []string{""},
		Statuses:      DefaultStatuses(),
		Settings:      Settings{ReadyStatusID: 2},
		Leases:        map[uint32]*model.Lease{},
		NextCommentID: 1,

		NextAttachmentID: 1,
	}
}

// NewState builds state and all indexes from a snapshot.
func NewState(snap *Snapshot) *State {
	s := &State{
		leases:      map[uint32]*model.Lease{},
		settings:    snap.Settings,
		seq:         snap.LastSeq,
		nextComment: snap.NextCommentID,
		nextAttach:  max(snap.NextAttachmentID, 1),
		attach:      map[uint32][]model.Attachment{},
		labelByName: map[string]uint32{},
		labelsByKey: map[string][]uint32{},

		projectByPrefix: map[string]uint16{},
		members:         make(map[string]bool, len(snap.Members)),
		agents:          make(map[AgentKey]uint8, len(snap.Agents)),
		hooks:           make(map[string]*Hook, len(snap.Hooks)),
		hookSecret:      make(map[string]HookSecret, len(snap.HookSecrets)),
		hookStatus:      make(map[string]HookStatus, len(snap.HookStatus)),
	}
	for i := range snap.Hooks {
		h := snap.Hooks[i]
		s.hooks[h.ID] = &h
	}
	for id, v := range snap.HookSecrets {
		s.hookSecret[id] = v
	}
	for id, v := range snap.HookStatus {
		s.hookStatus[id] = v
	}
	for _, m := range snap.Members {
		s.members[m.Principal] = m.Current
	}
	for _, a := range snap.Agents {
		s.setAgent(AgentKey{a.Principal, a.Agent}, a.Avatar, true)
	}
	for i := range snap.Projects {
		p := snap.Projects[i]
		s.setProject(p.ID, &p)
	}
	if s.nextComment == 0 {
		s.nextComment = 1
	}
	s.labelNames = append([]string{""}, nil...)
	for i, name := range snap.Labels {
		if i == 0 {
			continue
		}
		s.internLabel(name)
	}
	s.setStatuses(snap.Statuses)

	maxN := uint32(0)
	for _, t := range snap.Tickets {
		if t.N > maxN {
			maxN = t.N
		}
	}
	s.tickets = make([]*model.Ticket, maxN+1)
	for _, t := range snap.Tickets {
		s.tickets[t.N] = t
	}
	s.nextTicket = max(snap.NextTicket, maxN+1)
	for id, o := range snap.CommentOwners {
		if o.N != 0 {
			s.setCommentOwner(uint64(id), o.N, o.Author)
		}
	}
	for _, o := range snap.Outcomes {
		s.outcomes = append(s.outcomes, outcomeRef{id: o.ID, agent: o.Agent, at: o.At.UnixNano(), passed: o.Passed})
	}
	for n, as := range snap.Attachments {
		if len(as) > 0 {
			s.attach[n] = as
		}
	}
	for n, l := range snap.Leases {
		s.leases[n] = l
		heap.Push(&s.leaseExp, leaseEntry{n: n, exp: l.ExpiresAt.UnixNano()})
	}
	s.rebuildIndexes()
	return s
}

func (s *State) setStatuses(sts []model.Status) {
	s.statuses = make(map[uint16]model.Status, len(sts))
	s.statusByName = make(map[string]uint16, len(sts))
	s.order = s.order[:0]
	for _, st := range sts {
		s.statuses[st.ID] = st
		s.statusByName[st.Name] = st.ID
		s.order = append(s.order, st.ID)
	}
	sort.Slice(s.order, func(i, j int) bool {
		a, b := s.statuses[s.order[i]], s.statuses[s.order[j]]
		if a.Category != b.Category {
			return a.Category < b.Category
		}
		if a.Position != b.Position {
			return a.Position < b.Position
		}
		return a.ID < b.ID
	})
}

// rebuildIndexes recomputes every derived structure from tickets + leases.
// Used on load and after status configuration changes.
func (s *State) rebuildIndexes() {
	s.all = roaring.New()
	s.byStatus = map[uint16]*roaring.Bitmap{}
	for i := range s.byCat {
		s.byCat[i] = roaring.New()
	}
	for i := range s.byPrio {
		s.byPrio[i] = roaring.New()
	}
	s.byLabel = map[uint32]*roaring.Bitmap{}
	s.byAssignee = map[string]*roaring.Bitmap{}
	s.byReporter = map[string]*roaring.Bitmap{}
	s.byProject = map[uint16]*roaring.Bitmap{}
	s.nums = make([][]uint32, len(s.projects))
	s.leased = roaring.New()
	s.depsOpen = roaring.New()
	s.kidsOpen = roaring.New()
	size := len(s.tickets)
	s.openDeps = make([]int32, size)
	s.openKids = make([]int32, size)
	s.unblocks = make([][]uint32, size)
	s.children = make([][]uint32, size)

	// Edges first, so openDeps can be computed in one pass afterwards.
	for _, t := range s.tickets {
		if t == nil {
			continue
		}
		s.indexScalar(t)
		for _, d := range t.DependsOn {
			s.unblocks[d] = append(s.unblocks[d], t.N)
		}
		if t.Parent != 0 {
			s.children[t.Parent] = append(s.children[t.Parent], t.N)
		}
	}
	for _, t := range s.tickets {
		if t == nil {
			continue
		}
		open := int32(0)
		for _, d := range t.DependsOn {
			if !s.satisfied(d) {
				open++
			}
		}
		s.openDeps[t.N] = open
		if open > 0 {
			s.depsOpen.Add(t.N)
		}
		if t.Parent != 0 && !s.statuses[t.StatusID].Satisfies() {
			s.openKids[t.Parent]++
			s.kidsOpen.Add(t.Parent)
		}
	}
	for n := range s.leases {
		s.leased.Add(n)
	}
}

func (s *State) ensure(n uint32) {
	for uint32(len(s.tickets)) <= n {
		s.tickets = append(s.tickets, nil)
		s.openDeps = append(s.openDeps, 0)
		s.openKids = append(s.openKids, 0)
		s.unblocks = append(s.unblocks, nil)
		s.children = append(s.children, nil)
	}
}

func bm[K comparable](m map[K]*roaring.Bitmap, k K) *roaring.Bitmap {
	b := m[k]
	if b == nil {
		b = roaring.New()
		m[k] = b
	}
	return b
}

func (s *State) indexScalar(t *model.Ticket) {
	n := t.N
	s.all.Add(n)
	bm(s.byProject, t.Project).Add(n)
	s.setNum(t.Project, t.Num, n)
	bm(s.byStatus, t.StatusID).Add(n)
	s.byCat[s.statuses[t.StatusID].Category].Add(n)
	s.byPrio[t.Priority].Add(n)
	for _, l := range t.Labels {
		bm(s.byLabel, l).Add(n)
	}
	bm(s.byAssignee, t.Assignee).Add(n)
	bm(s.byReporter, t.Reporter).Add(n)
}

func (s *State) unindexScalar(t *model.Ticket) {
	n := t.N
	s.all.Remove(n)
	if b := s.byProject[t.Project]; b != nil {
		b.Remove(n)
	}
	s.setNum(t.Project, t.Num, 0)
	if b := s.byStatus[t.StatusID]; b != nil {
		b.Remove(n)
	}
	s.byCat[s.statuses[t.StatusID].Category].Remove(n)
	s.byPrio[t.Priority].Remove(n)
	for _, l := range t.Labels {
		if b := s.byLabel[l]; b != nil {
			b.Remove(n)
		}
	}
	if b := s.byAssignee[t.Assignee]; b != nil {
		b.Remove(n)
	}
	if b := s.byReporter[t.Reporter]; b != nil {
		b.Remove(n)
	}
}

// index adds t's contribution to every derived structure. The symmetric
// inverse is unindex; replace(old,new) = unindex(old) + index(new).
func (s *State) index(t *model.Ticket) {
	n := t.N
	s.indexScalar(t)
	if t.Parent != 0 {
		s.children[t.Parent] = insertSorted(s.children[t.Parent], n)
		if !s.statuses[t.StatusID].Satisfies() {
			s.openKids[t.Parent]++
			s.syncKidsOpen(t.Parent)
		}
	}
	open := int32(0)
	for _, d := range t.DependsOn {
		s.unblocks[d] = insertSorted(s.unblocks[d], n)
		if !s.satisfied(d) {
			open++
		}
	}
	s.openDeps[n] = open
	s.syncDepsOpen(n)
	if !s.statuses[t.StatusID].Satisfies() {
		for _, x := range s.unblocks[n] {
			s.openDeps[x]++
			s.syncDepsOpen(x)
		}
	}
}

func (s *State) unindex(t *model.Ticket) {
	n := t.N
	if !s.statuses[t.StatusID].Satisfies() {
		for _, x := range s.unblocks[n] {
			s.openDeps[x]--
			s.syncDepsOpen(x)
		}
	}
	for _, d := range t.DependsOn {
		s.unblocks[d] = removeSorted(s.unblocks[d], n)
	}
	s.openDeps[n] = 0
	s.depsOpen.Remove(n)
	if t.Parent != 0 {
		s.children[t.Parent] = removeSorted(s.children[t.Parent], n)
		if !s.statuses[t.StatusID].Satisfies() {
			s.openKids[t.Parent]--
			s.syncKidsOpen(t.Parent)
		}
	}
	s.unindexScalar(t)
}

func (s *State) syncKidsOpen(n uint32) {
	if s.openKids[n] > 0 {
		s.kidsOpen.Add(n)
	} else {
		s.kidsOpen.Remove(n)
	}
}

func (s *State) syncDepsOpen(n uint32) {
	if s.openDeps[n] > 0 {
		s.depsOpen.Add(n)
	} else {
		s.depsOpen.Remove(n)
	}
}

// replace swaps the ticket at t.N (old may be nil for create, nt nil for
// rollback of a create) keeping indexes consistent.
func (s *State) replace(old, nt *model.Ticket) {
	if old != nil {
		s.unindex(old)
	}
	if nt != nil {
		s.ensure(nt.N)
		s.tickets[nt.N] = nt
		s.index(nt)
	} else if old != nil {
		s.tickets[old.N] = nil
		// Trim trailing nils so len(tickets) tracks the next id.
		for len(s.tickets) > 1 && s.tickets[len(s.tickets)-1] == nil {
			last := len(s.tickets) - 1
			s.tickets = s.tickets[:last]
			s.openDeps = s.openDeps[:last]
			s.openKids = s.openKids[:last]
			s.unblocks = s.unblocks[:last]
			s.children = s.children[:last]
		}
	}
}

func (s *State) satisfied(n uint32) bool {
	t := s.ticket(n)
	return t != nil && s.statuses[t.StatusID].Satisfies()
}

func (s *State) ticket(n uint32) *model.Ticket {
	if n == 0 || int(n) >= len(s.tickets) {
		return nil
	}
	return s.tickets[n]
}

func (s *State) nextN() uint32 { return s.nextTicket }

// --- projects and ticket ids -----------------------------------------------

// NoProjectsHint tells a caller how to get past an empty workspace.
const NoProjectsHint = "an admin must create a project first: in Settings, with POST /v1/projects, or with qt project add PREFIX name"

func (s *State) project(id uint16) *model.Project {
	if int(id) >= len(s.projects) {
		return nil
	}
	return s.projects[id]
}

// setProject installs p as project id (nil removes it), keeping the prefix
// map in step. Removal is only for projects that never issued an id, so no
// ticket refers to it.
func (s *State) setProject(id uint16, p *model.Project) {
	if old := s.project(id); old != nil && s.projectByPrefix[old.Prefix] == id {
		delete(s.projectByPrefix, old.Prefix)
	}
	for int(id) >= len(s.projects) {
		s.projects = append(s.projects, nil)
	}
	for int(id) >= len(s.nums) {
		s.nums = append(s.nums, nil)
	}
	s.projects[id] = p
	if p != nil {
		s.projectByPrefix[p.Prefix] = id
		return
	}
	s.nums[id] = nil
	delete(s.byProject, id)
	for len(s.projects) > 0 && s.projects[len(s.projects)-1] == nil {
		s.projects = s.projects[:len(s.projects)-1]
	}
	s.nums = s.nums[:min(len(s.nums), len(s.projects))]
}

func (s *State) setNum(pid uint16, num, n uint32) {
	for int(pid) >= len(s.nums) {
		s.nums = append(s.nums, nil)
	}
	ns := s.nums[pid]
	if n == 0 && int(num) >= len(ns) {
		return
	}
	for int(num) >= len(ns) {
		ns = append(ns, 0)
	}
	ns[num] = n
	s.nums[pid] = ns
}

// projectList returns the projects in id order.
func (s *State) projectList() []*model.Project {
	out := make([]*model.Project, 0, len(s.projects))
	for _, p := range s.projects {
		if p != nil {
			out = append(out, p)
		}
	}
	return out
}

// onlyProject returns the workspace's project when it has exactly one.
func (s *State) onlyProject() (*model.Project, bool) {
	var only *model.Project
	for _, p := range s.projects {
		if p == nil {
			continue
		}
		if only != nil {
			return nil, false
		}
		only = p
	}
	return only, only != nil
}

// projectsHint lists the prefixes, or says how to create the first project.
func (s *State) projectsHint() string {
	ps := s.projectList()
	if len(ps) == 0 {
		return NoProjectsHint
	}
	names := make([]string, len(ps))
	for i, p := range ps {
		names[i] = p.Prefix
	}
	return "projects: " + strings.Join(names, ", ")
}

// lookupProject finds a project by prefix (case-insensitive).
func (s *State) lookupProject(prefix string) (*model.Project, error) {
	if id, ok := s.projectByPrefix[model.NormalizePrefix(prefix)]; ok {
		return s.projects[id], nil
	}
	return nil, model.Invalid("unknown project %q", strings.TrimSpace(prefix)).WithHint(s.projectsHint())
}

// ProjectPrefix returns a project's canonical prefix, or invalid when no
// project has it.
func (s *State) ProjectPrefix(prefix string) (string, error) {
	p, err := s.lookupProject(prefix)
	if err != nil {
		return "", err
	}
	return p.Prefix, nil
}

// idProject picks the project an id names: its prefix's, or for a bare
// number the workspace's only project.
func (s *State) idProject(raw, prefix string) (*model.Project, error) {
	if prefix == "" {
		if p, ok := s.onlyProject(); ok {
			return p, nil
		}
		if len(s.projectList()) == 0 {
			return nil, model.NotFound("ticket %s not found: the workspace has no projects yet", strings.TrimSpace(raw)).WithHint(NoProjectsHint)
		}
		return nil, model.Invalid("ticket id %q needs a project prefix", strings.TrimSpace(raw)).WithHint(s.projectsHint())
	}
	if id, ok := s.projectByPrefix[prefix]; ok {
		return s.projects[id], nil
	}
	return nil, model.NotFound("no project with prefix %s", prefix).WithHint(s.projectsHint())
}

// Resolve maps an external ticket id (AUTH-12, auth-12, or a bare 12 when
// the workspace has one project) to its internal number, in O(1).
func (s *State) Resolve(raw string) (uint32, error) {
	prefix, num, err := model.SplitID(raw)
	if err != nil {
		return 0, err
	}
	p, err := s.idProject(raw, prefix)
	if err != nil {
		return 0, err
	}
	if ns := s.nums[p.ID]; int(num) < len(ns) && ns[num] != 0 {
		return ns[num], nil
	}
	return 0, model.NotFound("ticket %s not found", model.FormatID(p.Prefix, num))
}

// CanonicalID normalises an id ("auth-07" → "AUTH-7"; a bare number gets the
// only project's prefix) without requiring the ticket or prefix to exist.
func (s *State) CanonicalID(raw string) (string, error) {
	prefix, num, err := model.SplitID(raw)
	if err != nil {
		return "", err
	}
	if prefix == "" {
		p, err := s.idProject(raw, prefix)
		if err != nil {
			return "", err
		}
		prefix = p.Prefix
	}
	return model.FormatID(prefix, num), nil
}

func isNotFound(err error) bool {
	me, ok := err.(*model.Error)
	return ok && me.Code == model.CodeNotFound
}

// id renders ticket n's external id ("" for 0 or a missing ticket).
func (s *State) id(n uint32) string {
	t := s.ticket(n)
	if t == nil {
		return ""
	}
	return model.FormatID(s.projects[t.Project].Prefix, t.Num)
}

// TicketID renders ticket n's external id ("" when it doesn't exist).
func (s *State) TicketID(n uint32) string { return s.id(n) }

func (s *State) ids(ns []uint32) []string {
	if len(ns) == 0 {
		return nil
	}
	out := make([]string, len(ns))
	for i, n := range ns {
		out[i] = s.id(n)
	}
	return out
}

// commentOn reports whether comment id exists on ticket n.
func (s *State) commentOn(n uint32, id uint64) bool {
	return id < uint64(len(s.commentOwr)) && s.commentOwr[id].n == n && s.ticket(n) != nil
}

// commentBy reports whether principal wrote comment id (which must exist).
func (s *State) commentBy(id uint64, principal string) bool {
	pid, ok := s.principalID[principal]
	return ok && s.commentOwr[id].author == pid
}

// commentAuthor names comment id's author (which must exist).
func (s *State) commentAuthor(id uint64) string { return s.principals[s.commentOwr[id].author] }

// internPrincipal returns principal's id in s.principals, adding it if new.
func (s *State) internPrincipal(name string) uint32 {
	if id, ok := s.principalID[name]; ok {
		return id
	}
	if s.principalID == nil {
		s.principalID = map[string]uint32{}
		s.principals = []string{""}
	}
	id := uint32(len(s.principals))
	s.principals = append(s.principals, name)
	s.principalID[name] = id
	return id
}

// setAttachments installs ticket n's attachment list (empty: none).
func (s *State) setAttachments(n uint32, as []model.Attachment) {
	if len(as) == 0 {
		delete(s.attach, n)
	} else {
		s.attach[n] = as
	}
}

// Attachments returns ticket n's attachments, oldest first. The slice is
// shared: callers must not modify it.
func (s *State) Attachments(n uint32) []model.Attachment { return s.attach[n] }

// Attachment returns attachment id on ticket n.
func (s *State) Attachment(n uint32, id uint64) (model.Attachment, bool) {
	for _, a := range s.attach[n] {
		if a.ID == id {
			return a, true
		}
	}
	return model.Attachment{}, false
}

// CommentLive reports whether comment id exists on ticket n (false once deleted).
func (s *State) CommentLive(n uint32, id uint64) bool { return s.commentOn(n, id) }

// setCommentOwner records comment id's ticket and author (n = 0: deleted).
func (s *State) setCommentOwner(id uint64, n uint32, author string) {
	for uint64(len(s.commentOwr)) <= id {
		s.commentOwr = append(s.commentOwr, commentRef{})
	}
	r := commentRef{n: n}
	if n != 0 {
		r.author = s.internPrincipal(author)
	}
	s.commentOwr[id] = r
}

func (s *State) isReady(n uint32) bool {
	t := s.ticket(n)
	return t != nil && t.StatusID == s.settings.ReadyStatusID && !s.leased.Contains(n) &&
		!s.depsOpen.Contains(n) && !s.kidsOpen.Contains(n)
}

func (s *State) readySet() *roaring.Bitmap {
	b := s.byStatus[s.settings.ReadyStatusID]
	if b == nil {
		return roaring.New()
	}
	r := b.Clone()
	r.AndNot(s.leased)
	r.AndNot(s.depsOpen)
	r.AndNot(s.kidsOpen)
	return r
}

func (s *State) openDepIDs(n uint32) []uint32 {
	t := s.ticket(n)
	if t == nil {
		return nil
	}
	var out []uint32
	for _, d := range t.DependsOn {
		if !s.satisfied(d) {
			out = append(out, d)
		}
	}
	return out
}

// --- labels ---------------------------------------------------------------

// NormalizeLabel lowercases and trims a label.
func NormalizeLabel(l string) string { return strings.ToLower(strings.TrimSpace(l)) }

func labelKey(name string) string {
	if i := strings.IndexByte(name, ':'); i > 0 {
		return name[:i]
	}
	return ""
}

func (s *State) internLabel(name string) uint32 {
	if id, ok := s.labelByName[name]; ok {
		return id
	}
	id := uint32(len(s.labelNames))
	s.labelNames = append(s.labelNames, name)
	s.labelByName[name] = id
	if k := labelKey(name); k != "" {
		s.labelsByKey[k] = append(s.labelsByKey[k], id)
	}
	return id
}

// dropLastLabel undoes the most recent internLabel.
func (s *State) dropLastLabel() {
	last := len(s.labelNames) - 1
	name := s.labelNames[last]
	s.labelNames = s.labelNames[:last]
	delete(s.labelByName, name)
	delete(s.byLabel, uint32(last))
	if k := labelKey(name); k != "" {
		ids := s.labelsByKey[k]
		s.labelsByKey[k] = ids[:len(ids)-1]
		if len(s.labelsByKey[k]) == 0 {
			delete(s.labelsByKey, k)
		}
	}
}

func (s *State) labelSet(ids []uint32) []string {
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = s.labelNames[id]
	}
	return out
}

// --- statuses -------------------------------------------------------------

func (s *State) statusName(id uint16) string { return s.statuses[id].Name }

func (s *State) lookupStatus(name string) (model.Status, error) {
	id, ok := s.statusByName[strings.TrimSpace(name)]
	if !ok {
		names := make([]string, 0, len(s.order))
		for _, sid := range s.order {
			names = append(names, s.statuses[sid].Name)
		}
		return model.Status{}, model.Invalid("unknown status %q", name).WithHint("statuses: " + strings.Join(names, ", "))
	}
	return s.statuses[id], nil
}

func (s *State) firstInCategory(c model.Category) (model.Status, bool) {
	for _, id := range s.order {
		if st := s.statuses[id]; st.Category == c {
			return st, true
		}
	}
	return model.Status{}, false
}

// --- small sorted-slice helpers -------------------------------------------

func insertSorted(xs []uint32, v uint32) []uint32 {
	i := sort.Search(len(xs), func(i int) bool { return xs[i] >= v })
	if i < len(xs) && xs[i] == v {
		return xs
	}
	xs = append(xs, 0)
	copy(xs[i+1:], xs[i:])
	xs[i] = v
	return xs
}

func removeSorted(xs []uint32, v uint32) []uint32 {
	i := sort.Search(len(xs), func(i int) bool { return xs[i] >= v })
	if i < len(xs) && xs[i] == v {
		return append(xs[:i], xs[i+1:]...)
	}
	return xs
}

func sortedUnique(xs []uint32) []uint32 {
	sort.Slice(xs, func(i, j int) bool { return xs[i] < xs[j] })
	out := xs[:0]
	for i, x := range xs {
		if i == 0 || x != xs[i-1] {
			out = append(out, x)
		}
	}
	return out
}

// --- lease expiry heap ----------------------------------------------------

type leaseEntry struct {
	n   uint32
	exp int64
}

type leaseHeap []leaseEntry

func (h leaseHeap) Len() int           { return len(h) }
func (h leaseHeap) Less(i, j int) bool { return h[i].exp < h[j].exp }
func (h leaseHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *leaseHeap) Push(x any)        { *h = append(*h, x.(leaseEntry)) }
func (h *leaseHeap) Pop() any {
	old := *h
	e := old[len(old)-1]
	*h = old[:len(old)-1]
	return e
}

// nextExpiry returns the earliest live lease expiry (unix nanos), pruning
// stale heap entries lazily. ok=false when there are no leases.
func (s *State) nextExpiry() (int64, bool) {
	for s.leaseExp.Len() > 0 {
		e := s.leaseExp[0]
		if l := s.leases[e.n]; l != nil && l.ExpiresAt.UnixNano() == e.exp {
			return e.exp, true
		}
		heap.Pop(&s.leaseExp)
	}
	return 0, false
}
