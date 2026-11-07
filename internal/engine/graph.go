package engine

import (
	"github.com/brendanstennett/quick-ticket/internal/model"
)

// pathTo returns a dependency path from → ... → to following depends_on
// edges, or nil if to is unreachable. Iterative DFS.
func (s *State) pathTo(from, to uint32) []uint32 {
	if from == to {
		return []uint32{from}
	}
	type frame struct {
		n uint32
		i int
	}
	visited := map[uint32]bool{from: true}
	stack := []frame{{n: from}}
	for len(stack) > 0 {
		top := &stack[len(stack)-1]
		t := s.ticket(top.n)
		if t == nil || top.i >= len(t.DependsOn) {
			stack = stack[:len(stack)-1]
			continue
		}
		d := t.DependsOn[top.i]
		top.i++
		if d == to {
			path := make([]uint32, 0, len(stack)+1)
			for _, f := range stack {
				path = append(path, f.n)
			}
			return append(path, d)
		}
		if !visited[d] {
			visited[d] = true
			stack = append(stack, frame{n: d})
		}
	}
	return nil
}

// PlanNode is one open ticket in a plan.
type PlanNode struct {
	ID        string   `json:"id"`
	Title     string   `json:"title"`
	Status    string   `json:"status"`
	Ready     bool     `json:"ready,omitempty"`
	Leased    string   `json:"leased_by,omitempty"`
	BlockedBy []string `json:"blocked_by,omitempty"`
}

// Plan is the dependency structure of the open work under a root.
type Plan struct {
	Root             string       `json:"root"`
	Waves            [][]PlanNode `json:"waves"`
	CriticalPath     []string     `json:"critical_path,omitempty"`
	Done             []string     `json:"done,omitempty"`
	ExternalBlockers []string     `json:"external_blockers,omitempty"`
	Open             int          `json:"open"`
	Total            int          `json:"total"`
}

// Plan groups the open descendants of root (or root alone when it has none)
// into parallel waves: wave k can start once waves < k are done. The
// critical path is the longest chain of open dependencies.
func (s *State) Plan(root uint32) (*Plan, error) {
	if s.ticket(root) == nil {
		return nil, model.NotFound("ticket %s not found", model.FormatID(root))
	}
	var nodes []uint32
	queue := append([]uint32(nil), s.children[root]...)
	seen := map[uint32]bool{root: true}
	for len(queue) > 0 {
		n := queue[0]
		queue = queue[1:]
		if seen[n] {
			continue
		}
		seen[n] = true
		nodes = append(nodes, n)
		queue = append(queue, s.children[n]...)
	}
	if len(nodes) == 0 {
		nodes = []uint32{root}
	}
	p := &Plan{Root: model.FormatID(root), Total: len(nodes), Waves: [][]PlanNode{}}
	inSet := map[uint32]bool{}
	var open []uint32
	for _, n := range nodes {
		if s.satisfied(n) {
			p.Done = append(p.Done, model.FormatID(n))
			continue
		}
		inSet[n] = true
		open = append(open, n)
	}
	p.Open = len(open)
	sortU32(open)

	// Kahn layering over open in-set edges. Edges to open tickets outside
	// the set are reported as external blockers.
	indeg := map[uint32]int{}
	ext := map[uint32]bool{}
	for _, n := range open {
		for _, d := range s.tickets[n].DependsOn {
			switch {
			case inSet[d]:
				indeg[n]++
			case !s.satisfied(d):
				ext[d] = true
			}
		}
	}
	level := map[uint32]int{}
	pred := map[uint32]uint32{}
	frontier := []uint32{}
	for _, n := range open {
		if indeg[n] == 0 {
			frontier = append(frontier, n)
		}
	}
	var lastOfLongest uint32
	depth := -1
	for len(frontier) > 0 {
		depth++
		wave := make([]PlanNode, 0, len(frontier))
		var next []uint32
		for _, n := range frontier {
			level[n] = depth
			lastOfLongest = n
			wave = append(wave, s.planNode(n))
			for _, x := range s.unblocks[n] {
				if !inSet[x] {
					continue
				}
				if _, ok := pred[x]; !ok || level[pred[x]] < depth {
					pred[x] = n
				}
				indeg[x]--
				if indeg[x] == 0 {
					next = append(next, x)
				}
			}
		}
		sortU32(next)
		p.Waves = append(p.Waves, wave)
		frontier = next
	}
	if depth >= 0 {
		var path []string
		for cur, ok := lastOfLongest, true; ok; cur, ok = pred[cur] {
			path = append([]string{model.FormatID(cur)}, path...)
		}
		p.CriticalPath = path
	}
	for d := range ext {
		p.ExternalBlockers = append(p.ExternalBlockers, model.FormatID(d))
	}
	sortStrings(p.ExternalBlockers)
	return p, nil
}

func (s *State) planNode(n uint32) PlanNode {
	t := s.tickets[n]
	pn := PlanNode{ID: model.FormatID(n), Title: t.Title, Status: s.statusName(t.StatusID), Ready: s.isReady(n)}
	if l := s.leases[n]; l != nil {
		pn.Leased = l.Holder
	}
	pn.BlockedBy = ids(s.openDepIDs(n))
	return pn
}
