package engine

import (
	"container/heap"
	"encoding/json"
	"time"

	"github.com/cutie-hq/cutie/internal/model"
)

// Tx is one command's view of State. Every mutation records an inverse in
// the undo journal so a failed command (or atomic batch) leaves memory
// exactly as it was.
type Tx struct {
	s     *State
	actor model.Actor
	now   time.Time

	undo     []func()
	events   []model.Event
	comments []model.Comment
	delComs  []uint64 // comment ids deleted
	atts     []AttachmentRow
	delAtts  []uint64 // attachment ids removed
	dirtyT   map[uint32]struct{}
	dirtyL   map[uint32]struct{}
	dirtyP   map[uint16]struct{}   // projects created, changed or deleted
	dirtyM   map[string]struct{}   // members added or removed
	dirtyA   map[AgentKey]struct{} // agent identities given an avatar
	dirtyH   map[string]struct{}   // hooks created, changed or deleted
	dirtyHK  map[string]struct{}   // hook secrets (and URLs) written
	dirtyHS  map[string]struct{}   // hook delivery status written
	labels   []uint32              // newly interned label ids
	statuses bool
	settings bool
}

func newTx(s *State, actor model.Actor, now time.Time) *Tx {
	return &Tx{s: s, actor: actor, now: now.UTC()}
}

func (tx *Tx) rollback() {
	for i := len(tx.undo) - 1; i >= 0; i-- {
		tx.undo[i]()
	}
	tx.undo = nil
}

// put publishes nt as the new version of ticket nt.N (old may be nil).
func (tx *Tx) put(old, nt *model.Ticket) {
	s := tx.s
	s.replace(old, nt)
	tx.undo = append(tx.undo, func() { s.replace(nt, old) })
	tx.markT(nt.N)
}

// remove deletes ticket old from state; the commit drops its row, comments
// and attachments.
func (tx *Tx) remove(old *model.Ticket) {
	s := tx.s
	s.replace(old, nil)
	tx.undo = append(tx.undo, func() { s.replace(nil, old) })
	tx.markT(old.N)
	if len(s.attach[old.N]) > 0 {
		tx.setAttachments(old.N, nil)
	}
}

// setAttachments replaces ticket n's attachment list (nil: none), journaling
// the previous one. Lists are replaced whole, never mutated.
func (tx *Tx) setAttachments(n uint32, as []model.Attachment) {
	s := tx.s
	prev := s.attach[n]
	s.setAttachments(n, as)
	tx.undo = append(tx.undo, func() { s.setAttachments(n, prev) })
}

// setCommentOwner records (or, with n = 0, clears) comment id's ticket and
// author.
func (tx *Tx) setCommentOwner(id uint64, n uint32, author string) {
	s := tx.s
	var prev commentRef
	if id < uint64(len(s.commentOwr)) {
		prev = s.commentOwr[id]
	}
	s.setCommentOwner(id, n, author)
	tx.undo = append(tx.undo, func() { s.commentOwr[id] = prev })
}

func (tx *Tx) markT(n uint32) {
	if tx.dirtyT == nil {
		tx.dirtyT = map[uint32]struct{}{}
	}
	tx.dirtyT[n] = struct{}{}
}

func (tx *Tx) setLease(n uint32, l *model.Lease) {
	s := tx.s
	prev, had := s.leases[n]
	apply := func(v *model.Lease) {
		if v == nil {
			delete(s.leases, n)
			s.leased.Remove(n)
		} else {
			s.leases[n] = v
			s.leased.Add(n)
		}
	}
	apply(l)
	if l != nil {
		heap.Push(&s.leaseExp, leaseEntry{n: n, exp: l.ExpiresAt.UnixNano()})
	}
	tx.undo = append(tx.undo, func() {
		if had {
			apply(prev)
		} else {
			apply(nil)
		}
	})
	if tx.dirtyL == nil {
		tx.dirtyL = map[uint32]struct{}{}
	}
	tx.dirtyL[n] = struct{}{}
}

// setProject installs (or, with p nil, removes) project id, journaling the
// previous entry. Entries are replaced, never mutated.
func (tx *Tx) setProject(id uint16, p *model.Project) {
	s := tx.s
	prev := s.project(id)
	s.setProject(id, p)
	tx.undo = append(tx.undo, func() { s.setProject(id, prev) })
	if tx.dirtyP == nil {
		tx.dirtyP = map[uint16]struct{}{}
	}
	tx.dirtyP[id] = struct{}{}
}

func (tx *Tx) intern(name string) uint32 {
	s := tx.s
	if id, ok := s.labelByName[name]; ok {
		return id
	}
	id := s.internLabel(name)
	tx.labels = append(tx.labels, id)
	tx.undo = append(tx.undo, s.dropLastLabel)
	return id
}

func (tx *Tx) emit(typ string, n uint32, payload any) {
	s := tx.s
	var raw json.RawMessage
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			panic(err) // payloads are internal maps; a failure is a bug
		}
		raw = b
	}
	s.seq++
	tx.undo = append(tx.undo, func() { s.seq-- })
	tx.events = append(tx.events, model.Event{
		Seq: s.seq, TS: tx.now, Actor: tx.actor.Name, Type: typ,
		Ticket: n, ID: s.id(n), Payload: raw,
	})
}

func (tx *Tx) seq() uint64 { return tx.s.seq }

// mergeInto folds a committed command's effects into the writer's batch.
func (tx *Tx) mergeInto(b *Batch) {
	b.Events = append(b.Events, tx.events...)
	b.Comments = append(b.Comments, tx.comments...)
	b.DeletedComments = append(b.DeletedComments, tx.delComs...)
	b.Attachments = append(b.Attachments, tx.atts...)
	b.RemovedAttachments = append(b.RemovedAttachments, tx.delAtts...)
	for n := range tx.dirtyT {
		b.dirtyT[n] = struct{}{}
	}
	for n := range tx.dirtyL {
		b.dirtyL[n] = struct{}{}
	}
	for id := range tx.dirtyP {
		b.dirtyP[id] = struct{}{}
	}
	for p := range tx.dirtyM {
		b.dirtyM[p] = struct{}{}
	}
	for k := range tx.dirtyA {
		if b.dirtyA == nil {
			b.dirtyA = map[AgentKey]struct{}{}
		}
		b.dirtyA[k] = struct{}{}
	}
	mergeSet(&b.dirtyH, tx.dirtyH)
	mergeSet(&b.dirtyHK, tx.dirtyHK)
	mergeSet(&b.dirtyHS, tx.dirtyHS)
	b.newLabels = append(b.newLabels, tx.labels...)
	b.Statuses = b.Statuses || tx.statuses
	b.SettingsDirty = b.SettingsDirty || tx.settings
}

func mergeSet(dst *map[string]struct{}, src map[string]struct{}) {
	if len(src) == 0 {
		return
	}
	if *dst == nil {
		*dst = make(map[string]struct{}, len(src))
	}
	for k := range src {
		(*dst)[k] = struct{}{}
	}
}
