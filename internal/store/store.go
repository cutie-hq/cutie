// Package store persists a tenant to its own SQLite file: an append-only
// event log plus projection tables that are loaded into memory on open.
package store

import (
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/RoaringBitmap/roaring/v2"
	_ "github.com/mattn/go-sqlite3" // registers "sqlite3"

	"github.com/cutie-hq/cutie/internal/engine"
	"github.com/cutie-hq/cutie/internal/model"
	"github.com/cutie-hq/cutie/internal/sqlmigrate"
)

//go:embed migrations/*.sql
var migrations embed.FS

// DB is one tenant database: a single write connection (owned by the
// tenant's writer goroutine) and a read-only pool.
type DB struct {
	path string
	w    *sql.DB
	r    *sql.DB

	insEvent, upTicket, delTicket, upLease, delLease, insProject, delProject,
	insLabel, insComment, delComment, delTicketComments, upIdem, upKV,
	insAttachment, delAttachment, delTicketAttachments *sql.Stmt

	commitsN atomic.Int64

	// fallbackFloor: the any-word fallback never drops a word in this many
	// tickets or fewer (tests lower it to exercise the drop).
	fallbackFloor int64

	closeOnce sync.Once
	closeErr  error

	ck     *sql.DB // dedicated checkpoint connection
	ckStop chan struct{}
	ckDone chan struct{}
}

// Sync is the durability mode for commits.
type Sync string

const (
	// SyncFull fsyncs every group commit: an acknowledged write survives
	// power loss. Write latency is bounded below by the disk's fsync time.
	SyncFull Sync = "full"
	// SyncNormal (WAL + synchronous=NORMAL) fsyncs only at checkpoints: an
	// acknowledged write survives a process crash, but the most recent
	// commits can be lost on power loss or an OS crash.
	SyncNormal Sync = "normal"
)

// Open opens (creating if needed) the tenant database at path with full
// durability. See OpenSync.
func Open(path string) (*DB, error) { return OpenSync(path, SyncFull) }

// OpenSync opens (creating if needed) the tenant database at path and
// applies migrations. A new database is seeded with default statuses and
// settings.
func OpenSync(path string, mode Sync) (*DB, error) {
	syncPragma := "FULL"
	switch mode {
	case SyncFull, "":
	case SyncNormal:
		syncPragma = "NORMAL"
	default:
		return nil, fmt.Errorf("unknown sync mode %q (full or normal)", mode)
	}
	wdsn := "file:" + url.PathEscape(path) + "?_journal_mode=WAL&_synchronous=" + syncPragma + "&_busy_timeout=5000&_foreign_keys=on&_txlock=immediate&_cache_size=-16000"
	w, err := sql.Open("sqlite3", wdsn)
	if err != nil {
		return nil, err
	}
	w.SetMaxOpenConns(1)
	w.SetMaxIdleConns(1)
	w.SetConnMaxLifetime(0)
	if err := w.Ping(); err != nil {
		w.Close()
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	db := &DB{path: path, w: w, fallbackFloor: fallbackFloor}
	if err := db.migrate(); err != nil {
		w.Close()
		return nil, err
	}
	// Checkpoints run in the background (see checkpointLoop) so the writer
	// never pays for one inside a commit.
	if _, err := w.Exec(`PRAGMA wal_autocheckpoint = 0`); err != nil {
		w.Close()
		return nil, err
	}
	if db.ck, err = sql.Open("sqlite3", "file:"+url.PathEscape(path)+"?_busy_timeout=5000&_synchronous="+syncPragma); err != nil {
		w.Close()
		return nil, err
	}
	db.ck.SetMaxOpenConns(1)
	db.ckStop, db.ckDone = make(chan struct{}), make(chan struct{})
	go db.checkpointLoop()
	rdsn := "file:" + url.PathEscape(path) + "?mode=ro&_busy_timeout=5000&_query_only=1"
	if db.r, err = sql.Open("sqlite3", rdsn); err != nil {
		w.Close()
		return nil, err
	}
	db.r.SetMaxOpenConns(8)
	if err := db.prepare(); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

// OpenReadOnlyDB opens an existing tenant database for inspection only:
// no migrations, no seeding, no checkpointing, no writes. It refuses a
// database whose schema differs from this binary's, so an admin tool never
// silently migrates a database a running server owns.
func OpenReadOnlyDB(path string) (*DB, error) {
	if _, err := os.Stat(path); err != nil {
		return nil, err
	}
	w, err := sql.Open("sqlite3", "file:"+url.PathEscape(path)+"?mode=ro&_busy_timeout=5000")
	if err != nil {
		return nil, err
	}
	w.SetMaxOpenConns(1)
	if err := sqlmigrate.Check(w, migrationFS(), path); err != nil {
		w.Close()
		return nil, err
	}
	return &DB{path: path, w: w, fallbackFloor: fallbackFloor}, nil
}

// migrationFS is the embedded migrations, rooted at their directory.
func migrationFS() fs.FS {
	sub, err := fs.Sub(migrations, "migrations")
	if err != nil {
		panic(err)
	}
	return sub
}

func latestMigration() (int, error) { return sqlmigrate.Latest(migrationFS()) }

// Close is idempotent: a reload may close a DB that already failed.
func (db *DB) Close() error {
	db.closeOnce.Do(func() { db.closeErr = db.close() })
	return db.closeErr
}

func (db *DB) close() error {
	if db.ckStop != nil {
		close(db.ckStop)
		<-db.ckDone
		db.ck.Close()
	}
	for _, s := range []*sql.Stmt{db.insEvent, db.upTicket, db.delTicket, db.upLease, db.delLease, db.insProject, db.delProject, db.insLabel, db.insComment, db.delComment, db.delTicketComments, db.upIdem, db.upKV,
		db.insAttachment, db.delAttachment, db.delTicketAttachments} {
		if s != nil {
			s.Close()
		}
	}
	var errs []error
	if db.r != nil {
		errs = append(errs, db.r.Close())
	}
	errs = append(errs, db.w.Close())
	return errors.Join(errs...)
}

func (db *DB) migrate() error {
	from, err := sqlmigrate.Up(db.w, migrationFS(), db.path)
	if err != nil {
		return err
	}
	if from == 0 {
		return db.seed()
	}
	return nil
}

// seed writes the default statuses and settings for a new workspace.
func (db *DB) seed() error {
	snap := engine.NewSnapshot()
	tx, err := db.w.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := writeStatuses(tx, snap.Statuses); err != nil {
		return err
	}
	set, _ := json.Marshal(snap.Settings)
	for k, v := range map[string]string{"settings": string(set), "last_seq": "0", "next_comment_id": "1"} {
		if _, err := tx.Exec(`INSERT INTO kv(key, value) VALUES (?, ?)`, k, v); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (db *DB) prepare() error {
	var err error
	p := func(q string) *sql.Stmt {
		if err != nil {
			return nil
		}
		var s *sql.Stmt
		s, err = db.w.Prepare(q)
		return s
	}
	db.insEvent = p(`INSERT INTO events(seq, ts, actor, type, ticket, id, payload) VALUES (?, ?, ?, ?, ?, ?, ?)`)
	// project, num and reporter are fixed at creation, so an update never touches them.
	db.upTicket = p(`INSERT INTO tickets(n, project, num, title, body, status_id, assignee, reporter, priority, labels, parent, depends_on, links, meta, version, created_seq, updated_seq, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(n) DO UPDATE SET title=excluded.title, body=excluded.body, status_id=excluded.status_id,
		  assignee=excluded.assignee, priority=excluded.priority, labels=excluded.labels, parent=excluded.parent,
		  depends_on=excluded.depends_on, links=excluded.links, meta=excluded.meta, version=excluded.version,
		  updated_seq=excluded.updated_seq, updated_at=excluded.updated_at`)
	db.delTicket = p(`DELETE FROM tickets WHERE n = ?`)
	db.upLease = p(`INSERT INTO leases(n, holder, agent, status_id, acquired_at, renewed_at, expires_at) VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(n) DO UPDATE SET holder=excluded.holder, agent=excluded.agent, status_id=excluded.status_id,
		  acquired_at=excluded.acquired_at, renewed_at=excluded.renewed_at, expires_at=excluded.expires_at`)
	db.delLease = p(`DELETE FROM leases WHERE n = ?`)
	db.insProject = p(`INSERT INTO projects(id, name, prefix, next_num) VALUES (?, ?, ?, ?)`)
	db.delProject = p(`DELETE FROM projects WHERE id = ?`)
	db.insLabel = p(`INSERT INTO labels(id, name) VALUES (?, ?)`)
	db.insComment = p(`INSERT INTO comments(id, n, author, agent, body, outcome, seq, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`)
	db.delComment = p(`DELETE FROM comments WHERE id = ?`)
	db.delTicketComments = p(`DELETE FROM comments WHERE n = ?`)
	db.insAttachment = p(`INSERT INTO attachments(id, n, name, size, content_type, sha256, object, author, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	db.delAttachment = p(`DELETE FROM attachments WHERE id = ?`)
	db.delTicketAttachments = p(`DELETE FROM attachments WHERE n = ?`)
	db.upIdem = p(`INSERT OR REPLACE INTO idempotency(key, body, at) VALUES (?, ?, ?)`)
	db.upKV = p(`INSERT INTO kv(key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`)
	return err
}

func jsonU32(xs []uint32) string {
	if len(xs) == 0 {
		return "[]"
	}
	b, _ := json.Marshal(xs)
	return string(b)
}

func nullable(b []byte) any {
	if len(b) == 0 {
		return nil
	}
	return string(b)
}

// Commit writes a batch in one transaction (implements engine.Persister).
func (db *DB) Commit(ctx context.Context, b *engine.Batch) error {
	tx, err := db.w.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	st := func(s *sql.Stmt) *sql.Stmt { return tx.StmtContext(ctx, s) }

	ins := st(db.insEvent)
	for _, e := range b.Events {
		if _, err := ins.Exec(e.Seq, e.TS.UnixNano(), e.Actor, e.Type, e.Ticket, e.ID, nullable(e.Payload)); err != nil {
			return fmt.Errorf("event %d: %w", e.Seq, err)
		}
	}
	if len(b.NewLabels) > 0 {
		s := st(db.insLabel)
		for _, l := range b.NewLabels {
			if _, err := s.Exec(l.ID, l.Name); err != nil {
				return fmt.Errorf("label %q: %w", l.Name, err)
			}
		}
	}
	// Changed projects are deleted, then the live ones re-inserted: all the
	// deletes first, so two renames that swap prefixes in one group commit
	// never collide on UNIQUE(prefix) halfway through.
	if len(b.Projects)+len(b.DeletedProjects) > 0 {
		del, ins := st(db.delProject), st(db.insProject)
		for _, id := range b.DeletedProjects {
			if _, err := del.Exec(id); err != nil {
				return fmt.Errorf("project %d: %w", id, err)
			}
		}
		for _, p := range b.Projects {
			if _, err := del.Exec(p.ID); err != nil {
				return fmt.Errorf("project %d: %w", p.ID, err)
			}
		}
		for _, p := range b.Projects {
			if _, err := ins.Exec(p.ID, p.Name, p.Prefix, p.NextNum); err != nil {
				return fmt.Errorf("project %s: %w", p.Prefix, err)
			}
		}
	}
	for _, m := range b.Members {
		if _, err := tx.Exec(`INSERT INTO members(principal, current) VALUES (?, ?)
			ON CONFLICT(principal) DO UPDATE SET current=excluded.current`, m.Principal, m.Current); err != nil {
			return fmt.Errorf("member %s: %w", m.Principal, err)
		}
	}
	for _, a := range b.Agents {
		if _, err := tx.Exec(`INSERT INTO agents(principal, agent, avatar) VALUES (?, ?, ?)
			ON CONFLICT(principal, agent) DO UPDATE SET avatar=excluded.avatar`, a.Principal, a.Agent, a.Avatar); err != nil {
			return fmt.Errorf("agent %s/%s: %w", a.Principal, a.Agent, err)
		}
	}
	if err := commitHooks(tx, b); err != nil {
		return err
	}
	if b.Statuses {
		if _, err := tx.Exec(`DELETE FROM statuses`); err != nil {
			return err
		}
		if err := writeStatuses(tx, b.StatusList); err != nil {
			return err
		}
	}
	if len(b.Tickets) > 0 {
		s := st(db.upTicket)
		for _, t := range b.Tickets {
			links := "[]"
			if len(t.Links) > 0 {
				lb, _ := json.Marshal(t.Links)
				links = string(lb)
			}
			if _, err := s.Exec(t.N, t.Project, t.Num, t.Title, t.Body, t.StatusID, t.Assignee, t.Reporter, t.Priority, jsonU32(t.Labels),
				t.Parent, jsonU32(t.DependsOn), links, nullable(t.Meta), t.Version, t.CreatedSeq, t.UpdatedSeq,
				t.CreatedAt.UnixNano(), t.UpdatedAt.UnixNano()); err != nil {
				return fmt.Errorf("ticket %d: %w", t.N, err)
			}
		}
	}
	if len(b.Deleted) > 0 {
		s := st(db.delTicket)
		for _, n := range b.Deleted {
			if _, err := s.Exec(n); err != nil {
				return err
			}
		}
	}
	if len(b.Leases) > 0 {
		up, del := st(db.upLease), st(db.delLease)
		for n, l := range b.Leases {
			if l == nil {
				_, err = del.Exec(n)
			} else {
				_, err = up.Exec(n, l.Holder, l.Agent, l.StatusID, l.AcquiredAt.UnixNano(), l.RenewedAt.UnixNano(), l.ExpiresAt.UnixNano())
			}
			if err != nil {
				return fmt.Errorf("lease %d: %w", n, err)
			}
		}
	}
	if len(b.Comments) > 0 {
		s := st(db.insComment)
		for _, c := range b.Comments {
			if _, err := s.Exec(c.ID, c.N, c.Author, c.Agent, c.Body, c.Outcome, c.Seq, c.CreatedAt.UnixNano()); err != nil {
				return fmt.Errorf("comment %d: %w", c.ID, err)
			}
		}
	}
	// Deletes run after the inserts: a comment added and deleted (or added to
	// a ticket deleted) in the same group commit must leave no row.
	if len(b.Deleted) > 0 {
		s := st(db.delTicketComments)
		for _, n := range b.Deleted {
			if _, err := s.Exec(n); err != nil {
				return fmt.Errorf("comments of ticket %d: %w", n, err)
			}
		}
	}
	if len(b.DeletedComments) > 0 {
		s := st(db.delComment)
		for _, id := range b.DeletedComments {
			if _, err := s.Exec(id); err != nil {
				return fmt.Errorf("comment %d: %w", id, err)
			}
		}
	}
	if len(b.Attachments) > 0 {
		s := st(db.insAttachment)
		for _, a := range b.Attachments {
			if _, err := s.Exec(a.ID, a.N, a.Name, a.Size, a.ContentType, a.SHA256, a.Object, a.Author, a.CreatedAt.UnixNano()); err != nil {
				return fmt.Errorf("attachment %d: %w", a.ID, err)
			}
		}
	}
	// As with comments, deletes run after the inserts.
	if len(b.Deleted) > 0 {
		s := st(db.delTicketAttachments)
		for _, n := range b.Deleted {
			if _, err := s.Exec(n); err != nil {
				return fmt.Errorf("attachments of ticket %d: %w", n, err)
			}
		}
	}
	if len(b.RemovedAttachments) > 0 {
		s := st(db.delAttachment)
		for _, id := range b.RemovedAttachments {
			if _, err := s.Exec(id); err != nil {
				return fmt.Errorf("attachment %d: %w", id, err)
			}
		}
	}
	if len(b.Idem) > 0 {
		s := st(db.upIdem)
		for _, r := range b.Idem {
			if _, err := s.Exec(r.Key, r.Body, r.At.UnixNano()); err != nil {
				return err
			}
		}
	}
	kv := st(db.upKV)
	if _, err := kv.Exec("last_seq", strconv.FormatUint(b.LastSeq, 10)); err != nil {
		return err
	}
	if _, err := kv.Exec("next_comment_id", strconv.FormatUint(b.NextCommentID, 10)); err != nil {
		return err
	}
	// Only a batch that added attachments moves the counter, so the rest
	// skip the write.
	if len(b.Attachments) > 0 {
		if _, err := kv.Exec("next_attachment_id", strconv.FormatUint(b.NextAttachmentID, 10)); err != nil {
			return err
		}
	}
	if b.SettingsDirty {
		set, _ := json.Marshal(b.Settings)
		if _, err := kv.Exec("settings", string(set)); err != nil {
			return err
		}
	}
	n := db.commitsN.Add(1)
	if n%1000 == 0 {
		cutoff := time.Now().Add(-25 * time.Hour).UnixNano()
		if _, err := tx.Exec(`DELETE FROM idempotency WHERE at < ?`, cutoff); err != nil {
			return err
		}
	}
	return tx.Commit()
}

type execer interface {
	Exec(query string, args ...any) (sql.Result, error)
}

func writeStatuses(tx execer, sts []model.Status) error {
	for _, s := range sts {
		if _, err := tx.Exec(`INSERT INTO statuses(id, name, category, position, satisfies_deps) VALUES (?, ?, ?, ?, ?)`,
			s.ID, s.Name, s.Category, s.Position, s.SatisfiesDeps); err != nil {
			return fmt.Errorf("status %q: %w", s.Name, err)
		}
	}
	return nil
}

// Load reads the projection tables into a snapshot, plus recent
// idempotency records.
func (db *DB) Load() (*engine.Snapshot, []engine.IdemRecord, error) {
	snap := &engine.Snapshot{Leases: map[uint32]*model.Lease{}, Labels: []string{""}}
	kv := map[string]string{}
	rows, err := db.w.Query(`SELECT key, value FROM kv`)
	if err != nil {
		return nil, nil, err
	}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			rows.Close()
			return nil, nil, err
		}
		kv[k] = v
	}
	rows.Close()
	if err := json.Unmarshal([]byte(kv["settings"]), &snap.Settings); err != nil {
		return nil, nil, fmt.Errorf("settings: %w", err)
	}
	snap.LastSeq, _ = strconv.ParseUint(kv["last_seq"], 10, 64)
	snap.NextCommentID, _ = strconv.ParseUint(kv["next_comment_id"], 10, 64)

	var maxSeq sql.NullInt64
	if err := db.w.QueryRow(`SELECT max(seq) FROM events`).Scan(&maxSeq); err != nil {
		return nil, nil, err
	}
	if uint64(maxSeq.Int64) != snap.LastSeq {
		return nil, nil, fmt.Errorf("store inconsistent: last_seq=%d but max(events.seq)=%d", snap.LastSeq, maxSeq.Int64)
	}

	// Ids are never reused: every ticket ever created has an event, so the
	// log (not the surviving rows) says which number comes next.
	var maxTicket sql.NullInt64
	if err := db.w.QueryRow(`SELECT max(ticket) FROM events`).Scan(&maxTicket); err != nil {
		return nil, nil, err
	}
	snap.NextTicket = uint32(maxTicket.Int64) + 1

	if rows, err = db.w.Query(`SELECT id, n, author, agent, outcome, created_at FROM comments ORDER BY id`); err != nil {
		return nil, nil, err
	}
	for rows.Next() {
		var id uint64
		var o engine.CommentOwner
		var agent, outcome string
		var at int64
		if err := rows.Scan(&id, &o.N, &o.Author, &agent, &outcome, &at); err != nil {
			rows.Close()
			return nil, nil, err
		}
		for uint64(len(snap.CommentOwners)) <= id {
			snap.CommentOwners = append(snap.CommentOwners, engine.CommentOwner{})
		}
		snap.CommentOwners[id] = o
		if outcome != "" { // the desk score's projection (T-203)
			snap.Outcomes = append(snap.Outcomes, engine.Outcome{ID: id, Agent: agent, At: time.Unix(0, at).UTC(), Passed: outcome == model.OutcomePassed})
		}
	}
	rows.Close()

	// Ids are never reused; the kv counter is written with every batch that
	// adds one, and max(id) guards a store written before it existed.
	snap.NextAttachmentID, _ = strconv.ParseUint(kv["next_attachment_id"], 10, 64)
	if rows, err = db.w.Query(`SELECT id, n, name, size, content_type, sha256, object, author, created_at FROM attachments ORDER BY id`); err != nil {
		return nil, nil, err
	}
	for rows.Next() {
		var n uint32
		var a model.Attachment
		var ca int64
		if err := rows.Scan(&a.ID, &n, &a.Name, &a.Size, &a.ContentType, &a.SHA256, &a.Object, &a.Author, &ca); err != nil {
			rows.Close()
			return nil, nil, err
		}
		a.CreatedAt = time.Unix(0, ca).UTC()
		if snap.Attachments == nil {
			snap.Attachments = map[uint32][]model.Attachment{}
		}
		snap.Attachments[n] = append(snap.Attachments[n], a)
		snap.NextAttachmentID = max(snap.NextAttachmentID, a.ID+1)
	}
	rows.Close()

	snap.Projects = []model.Project{}
	if rows, err = db.w.Query(`SELECT id, name, prefix, next_num FROM projects ORDER BY id`); err != nil {
		return nil, nil, err
	}
	for rows.Next() {
		var p model.Project
		if err := rows.Scan(&p.ID, &p.Name, &p.Prefix, &p.NextNum); err != nil {
			rows.Close()
			return nil, nil, err
		}
		snap.Projects = append(snap.Projects, p)
	}
	rows.Close()

	if rows, err = db.w.Query(`SELECT principal, current FROM members ORDER BY principal`); err != nil {
		return nil, nil, err
	}
	for rows.Next() {
		var m engine.Member
		if err := rows.Scan(&m.Principal, &m.Current); err != nil {
			rows.Close()
			return nil, nil, err
		}
		snap.Members = append(snap.Members, m)
	}
	rows.Close()

	if rows, err = db.w.Query(`SELECT principal, agent, avatar FROM agents ORDER BY principal, agent`); err != nil {
		return nil, nil, err
	}
	for rows.Next() {
		var a engine.AgentAvatar
		if err := rows.Scan(&a.Principal, &a.Agent, &a.Avatar); err != nil {
			rows.Close()
			return nil, nil, err
		}
		snap.Agents = append(snap.Agents, a)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, nil, err
	}
	rows.Close()

	if err := loadHooks(db.w, snap); err != nil {
		return nil, nil, err
	}

	if rows, err = db.w.Query(`SELECT id, name, category, position, satisfies_deps FROM statuses`); err != nil {
		return nil, nil, err
	}
	for rows.Next() {
		var s model.Status
		if err := rows.Scan(&s.ID, &s.Name, &s.Category, &s.Position, &s.SatisfiesDeps); err != nil {
			rows.Close()
			return nil, nil, err
		}
		snap.Statuses = append(snap.Statuses, s)
	}
	rows.Close()

	if rows, err = db.w.Query(`SELECT id, name FROM labels ORDER BY id`); err != nil {
		return nil, nil, err
	}
	for rows.Next() {
		var id int
		var name string
		if err := rows.Scan(&id, &name); err != nil {
			rows.Close()
			return nil, nil, err
		}
		if id != len(snap.Labels) {
			rows.Close()
			return nil, nil, fmt.Errorf("label ids not contiguous at %d", id)
		}
		snap.Labels = append(snap.Labels, name)
	}
	rows.Close()

	if rows, err = db.w.Query(`SELECT n, project, num, title, body, status_id, assignee, reporter, priority, labels, parent, depends_on, links, meta,
		version, created_seq, updated_seq, created_at, updated_at FROM tickets ORDER BY n`); err != nil {
		return nil, nil, err
	}
	for rows.Next() {
		t := &model.Ticket{}
		var labels, deps, links string
		var meta sql.NullString
		var ca, ua int64
		if err := rows.Scan(&t.N, &t.Project, &t.Num, &t.Title, &t.Body, &t.StatusID, &t.Assignee, &t.Reporter, &t.Priority, &labels, &t.Parent,
			&deps, &links, &meta, &t.Version, &t.CreatedSeq, &t.UpdatedSeq, &ca, &ua); err != nil {
			rows.Close()
			return nil, nil, err
		}
		if err := errors.Join(unmarshalNonEmpty(labels, &t.Labels), unmarshalNonEmpty(deps, &t.DependsOn),
			unmarshalNonEmpty(links, &t.Links)); err != nil {
			rows.Close()
			return nil, nil, fmt.Errorf("ticket %d: %w", t.N, err)
		}
		if meta.Valid {
			t.Meta = json.RawMessage(meta.String)
		}
		t.CreatedAt, t.UpdatedAt = time.Unix(0, ca).UTC(), time.Unix(0, ua).UTC()
		snap.Tickets = append(snap.Tickets, t)
	}
	rows.Close()

	if rows, err = db.w.Query(`SELECT n, holder, agent, status_id, acquired_at, renewed_at, expires_at FROM leases`); err != nil {
		return nil, nil, err
	}
	for rows.Next() {
		var n uint32
		l := &model.Lease{}
		var a, r, e int64
		if err := rows.Scan(&n, &l.Holder, &l.Agent, &l.StatusID, &a, &r, &e); err != nil {
			rows.Close()
			return nil, nil, err
		}
		l.AcquiredAt, l.RenewedAt, l.ExpiresAt = time.Unix(0, a).UTC(), time.Unix(0, r).UTC(), time.Unix(0, e).UTC()
		snap.Leases[n] = l
	}
	rows.Close()

	var idem []engine.IdemRecord
	cutoff := time.Now().Add(-24 * time.Hour).UnixNano()
	if rows, err = db.w.Query(`SELECT key, body, at FROM idempotency WHERE at >= ?`, cutoff); err != nil {
		return nil, nil, err
	}
	for rows.Next() {
		var r engine.IdemRecord
		var at int64
		if err := rows.Scan(&r.Key, &r.Body, &at); err != nil {
			rows.Close()
			return nil, nil, err
		}
		r.At = time.Unix(0, at)
		idem = append(idem, r)
	}
	rows.Close()
	return snap, idem, rows.Err()
}

func unmarshalNonEmpty(s string, v any) error {
	if s == "" || s == "[]" {
		return nil
	}
	return json.Unmarshal([]byte(s), v)
}

// Comments returns a ticket's comments in order.
func (db *DB) Comments(ctx context.Context, n uint32, limit int) ([]model.Comment, error) {
	if limit <= 0 || limit > 1000 {
		limit = 1000
	}
	rows, err := db.r.QueryContext(ctx, `SELECT id, author, body, outcome, seq, created_at FROM comments WHERE n = ? ORDER BY id LIMIT ?`, n, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.Comment
	for rows.Next() {
		c := model.Comment{N: n}
		var at int64
		if err := rows.Scan(&c.ID, &c.Author, &c.Body, &c.Outcome, &c.Seq, &at); err != nil {
			return nil, err
		}
		c.CreatedAt = time.Unix(0, at).UTC()
		out = append(out, c)
	}
	return out, rows.Err()
}

// SearchCap is the most matches a full-text search returns. A search whose
// every-word matches number more is refused rather than truncated; FTS5 stops
// returning rows after SearchCap+1, though a prefix term's postings are read
// in full first. A ranked any-word fallback keeps its best SearchCap.
const SearchCap = 10000

// SearchMaxWords and SearchMaxBytes cap a search's text (T-211); past
// either the search is refused as invalid before any SQL runs. Words are
// counted as the tokenizer splits them (searchWords). Uncapped,
// thousands of words cost seconds of MATCH and failed inside SQLite (one
// statement stems every word, two variables each) as an internal error.
// Agents search with 3–10 words (the eval's most is 10, 73 bytes); the
// headroom is for a pasted error line or a title plus a sentence, since a
// refusal costs the agent a turn.
const (
	SearchMaxWords = 64
	SearchMaxBytes = 2048
)

// Match modes for SearchOpts.
const (
	MatchAuto = ""    // every word, then partial matches (see SearchWith)
	MatchAll  = "all" // every word only
	MatchAny  = "any" // any word
)

// Partial matches under every-word ones (T-131): a ranked MatchAuto search
// that fewer than partialBelow tickets match in full appends its best
// partialMax partial matches below them. Common words ("who", "what") give
// a search a few every-word hits that can leave out the ticket that misses
// one word. Measured on the T-70 eval: appending every partial match finds
// 13 more haiku first searches, the best 10 find 9, for a fifth of the
// added page.
const (
	partialBelow = 50 // the default page an agent reads
	partialMax   = 10
)

// SearchOpts shapes a search.
type SearchOpts struct {
	Match string // MatchAuto, MatchAll or MatchAny
	// Rank orders the hits by relevance: BM25, a title match weighted as
	// five body or comment matches. It costs about 1 µs per hit.
	Rank bool
}

// SearchResult is a search's hits.
type SearchResult struct {
	Hits   *roaring.Bitmap
	Ranked []uint32 // Hits, best first (non-nil when Rank)
	Any    bool     // some or all hits match only some of the words
	// Full holds the hits that have every word when partial matches were
	// appended below them; they lead Ranked. Nil otherwise.
	Full *roaring.Bitmap
}

// Search returns every ticket matching every word of q (MatchAll, unranked).
func (db *DB) Search(ctx context.Context, q string) (*roaring.Bitmap, error) {
	r, err := db.SearchWith(ctx, q, SearchOpts{Match: MatchAll})
	if err != nil {
		return nil, err
	}
	return r.Hits, nil
}

// SearchWith runs a full-text query over title, body and comments. Plain
// words are ANDed across the ticket: each must appear in its title, body or
// any of its comments. A prefix (word*) matches stems, plus what the
// workspace's words starting with it match (expandPrefixes), so a half-typed
// word finds its tickets. FTS5 syntax is not exposed.
//
// Over SearchCap every-word matches it fails with too_broad: unranked, there
// is no useful order to truncate by. With MatchAuto, a search of two or more
// words that no ticket matches in full falls back to tickets matching any of
// them (T-71): agents search from memory, a word or two of four is usually
// off, and zero hits costs them a turn. The fallback leaves out words in more
// than a tenth of the tickets (fallbackCommon), so ranking stays cheap. A
// ranked one that fewer than partialBelow tickets match in full gets the best
// partialMax partial matches of that same OR appended (T-131), with Full
// marking the every-word hits. Unranked, nothing is appended: an order other
// than relevance would mix the two. Text over SearchMaxBytes or
// SearchMaxWords is invalid.
func (db *DB) SearchWith(ctx context.Context, q string, o SearchOpts) (*SearchResult, error) {
	if len(q) > SearchMaxBytes {
		return nil, model.Invalid("search: %d bytes, over the %d allowed", len(q), SearchMaxBytes).
			WithHint("search with fewer words")
	}
	if n := searchWords(q); n > SearchMaxWords {
		return nil, model.Invalid("search: %d words, over the %d allowed", n, SearchMaxWords).
			WithHint("search with fewer words")
	}
	raw := ftsTerms(q)
	if len(raw) == 0 {
		r := &SearchResult{Hits: roaring.New()}
		if o.Rank {
			r.Ranked = []uint32{}
		}
		return r, nil
	}
	terms, err := db.expandPrefixes(ctx, raw)
	if err != nil {
		return nil, err
	}
	if o.Match != MatchAny {
		// One row per ticket holds its title, body and comments (migration
		// 0006), so FTS5 ANDs the terms across the whole ticket itself. The
		// AND is explicit: FTS5 rejects an implicit one beside an expanded
		// prefix's parenthesised OR.
		r, err := db.match(ctx, strings.Join(terms, " AND "), o.Rank, false, SearchCap+1)
		if err != nil || o.Match == MatchAll || len(terms) < 2 {
			return r, err
		}
		if full := r.Hits.GetCardinality(); full > 0 {
			if !o.Rank || full >= partialBelow {
				return r, nil
			}
			return db.appendPartial(ctx, r, raw, terms)
		}
	}
	if len(terms) > 1 {
		if terms, err = db.dropCommon(ctx, raw, terms); err != nil {
			return nil, err
		}
	}
	r, err := db.match(ctx, strings.Join(terms, " OR "), o.Rank, o.Rank, SearchCap+1)
	if r != nil {
		r.Any = true
	}
	return r, err
}

// appendPartial appends to full, a ranked search's every-word hits, the best
// partialMax tickets of its any-word fallback that full doesn't hold.
func (db *DB) appendPartial(ctx context.Context, full *SearchResult, raw, terms []string) (*SearchResult, error) {
	terms, err := db.dropCommon(ctx, raw, terms)
	if err != nil {
		return nil, err
	}
	// The OR's best rows may include the every-word hits; read enough to
	// get partialMax past them.
	n := len(full.Ranked)
	or, err := db.match(ctx, strings.Join(terms, " OR "), true, true, n+partialMax)
	if err != nil {
		return nil, err
	}
	r := &SearchResult{Hits: full.Hits.Clone(), Ranked: full.Ranked, Full: full.Hits}
	for _, h := range or.Ranked {
		if len(r.Ranked) == n+partialMax {
			break
		}
		if !r.Hits.Contains(h) {
			r.Hits.Add(h)
			r.Ranked = append(r.Ranked, h)
		}
	}
	if len(r.Ranked) == n {
		return full, nil // no ticket has only some of the words
	}
	r.Any = true
	return r, nil
}

// match runs one MATCH, reading at most limit rows (SearchCap+1 tells a
// too_broad search). Ranked, it orders by BM25; keepBest keeps the best
// SearchCap of a larger result instead of refusing it as too_broad.
func (db *DB) match(ctx context.Context, expr string, rank, keepBest bool, limit int) (*SearchResult, error) {
	sql := `SELECT rowid FROM tickets_fts WHERE tickets_fts MATCH ?`
	if rank {
		sql += ` ORDER BY bm25(tickets_fts, 5.0, 1.0, 1.0)`
	}
	rows, err := db.r.QueryContext(ctx, sql+` LIMIT ?`, expr, limit)
	if err != nil {
		return nil, model.Invalid("search: %v", err)
	}
	defer rows.Close()
	out := &SearchResult{Hits: roaring.New()}
	if rank {
		out.Ranked = []uint32{}
	}
	for rows.Next() {
		var n uint32
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		if keepBest && out.Hits.GetCardinality() == SearchCap {
			break
		}
		out.Hits.Add(n)
		if rank {
			out.Ranked = append(out.Ranked, n)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if out.Hits.GetCardinality() > SearchCap {
		return nil, model.Errf(model.CodeTooBroad, "search matches over %d tickets", SearchCap).
			WithHint("add words or a longer prefix")
	}
	return out, nil
}

// ftsTerms quotes each term so user input can't inject FTS5 operators; a
// trailing * on a term is kept as a prefix match. A word with nothing the
// tokenizer indexes ("-", "—") is dropped: on its own it would be an empty
// phrase, which matches nothing.
func ftsTerms(q string) []string {
	var terms []string
	for _, f := range strings.Fields(q) {
		prefix := strings.HasSuffix(f, "*")
		f = strings.Trim(f, "*")
		if !strings.ContainsFunc(f, isTokenRune) {
			continue
		}
		f = strings.ReplaceAll(f, `"`, `""`)
		t := `"` + f + `"`
		if prefix {
			t += "*"
		}
		terms = append(terms, t)
	}
	return terms
}

// searchWords counts the words FTS5 searches in q, split as the tokenizer
// splits them: claim-next is two, a phrase, and punctuation is none. A
// hyphenated run is one term but every word of it is matched (T-211).
func searchWords(q string) int {
	return len(strings.FieldsFunc(q, func(r rune) bool { return !isTokenRune(r) }))
}

// isTokenRune: the unicode61 tokenizer's word characters (categories L*, N*
// and Co); everything else separates words.
func isTokenRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsNumber(r) || unicode.Is(unicode.Co, r)
}

// EventsSince returns up to limit events with seq > after, in order.
func (db *DB) EventsSince(ctx context.Context, after uint64, limit int) ([]model.Event, error) {
	rows, err := db.r.QueryContext(ctx, `SELECT seq, ts, actor, type, ticket, id, payload FROM events WHERE seq > ? ORDER BY seq LIMIT ?`, after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanEvents(rows)
}

// AllEvents streams every event in order to fn (used by rebuild).
func (db *DB) AllEvents(ctx context.Context, fn func(model.Event) error) error {
	rows, err := db.w.QueryContext(ctx, `SELECT seq, ts, actor, type, ticket, id, payload FROM events ORDER BY seq`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		e, err := scanEvent(rows)
		if err != nil {
			return err
		}
		if err := fn(e); err != nil {
			return err
		}
	}
	return rows.Err()
}

// Actors lists every principal that has written an event, except the
// system actor (lease expiry). It backfills local boards' membership.
func (db *DB) Actors(ctx context.Context) ([]string, error) {
	rows, err := db.w.QueryContext(ctx, `SELECT DISTINCT actor FROM events WHERE actor <> 'system' ORDER BY actor`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var a string
		if err := rows.Scan(&a); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// FormerMember reports whether p was removed from the workspace (the
// members projection). `qt admin invite add` checks it read-only, since it
// can't reach a running server's writer.
func (db *DB) FormerMember(ctx context.Context, p string) (bool, error) {
	var current bool
	err := db.w.QueryRowContext(ctx, `SELECT current FROM members WHERE principal = ?`, p).Scan(&current)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil && !current, err
}

// commentPage is how many comments EachComment reads at a time. A comment
// can be 64 KiB, so a page holds at most 8 MiB.
const commentPage = 128

// EachComment calls fn with every comment up to event maxSeq, in ticket
// order, then id order (the export reads them this way). It reads a page
// at a time and calls fn between reads, so a slow fn (an export to a
// stalled client) holds no read snapshot: one would make the idle-time
// TRUNCATE checkpoint, and the writer it locks out, wait the busy timeout.
func (db *DB) EachComment(ctx context.Context, maxSeq uint64, fn func(model.Comment) error) error {
	var n uint32
	var id uint64
	for {
		rows, err := db.r.QueryContext(ctx, `SELECT id, n, author, body, outcome, created_at FROM comments
			WHERE (n, id) > (?, ?) AND seq <= ? ORDER BY n, id LIMIT ?`, n, id, maxSeq, commentPage)
		if err != nil {
			return err
		}
		page := make([]model.Comment, 0, commentPage)
		for rows.Next() {
			var c model.Comment
			var at int64
			if err := rows.Scan(&c.ID, &c.N, &c.Author, &c.Body, &c.Outcome, &at); err != nil {
				rows.Close()
				return err
			}
			c.CreatedAt = time.Unix(0, at).UTC()
			page = append(page, c)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
		for _, c := range page {
			if err := fn(c); err != nil {
				return err
			}
		}
		if len(page) < commentPage {
			return nil
		}
		n, id = page[len(page)-1].N, page[len(page)-1].ID
	}
}

// AllComments returns every comment (used by rebuild verification).
func (db *DB) AllComments(ctx context.Context) ([]model.Comment, error) {
	rows, err := db.w.QueryContext(ctx, `SELECT id, n, author, agent, body, outcome, seq, created_at FROM comments ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.Comment
	for rows.Next() {
		var c model.Comment
		var at int64
		if err := rows.Scan(&c.ID, &c.N, &c.Author, &c.Agent, &c.Body, &c.Outcome, &c.Seq, &at); err != nil {
			return nil, err
		}
		c.CreatedAt = time.Unix(0, at).UTC()
		out = append(out, c)
	}
	return out, rows.Err()
}

func scanEvents(rows *sql.Rows) ([]model.Event, error) {
	var out []model.Event
	for rows.Next() {
		e, err := scanEvent(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func scanEvent(rows *sql.Rows) (model.Event, error) {
	var e model.Event
	var ts int64
	var payload sql.NullString
	if err := rows.Scan(&e.Seq, &ts, &e.Actor, &e.Type, &e.Ticket, &e.ID, &payload); err != nil {
		return e, err
	}
	e.TS = time.Unix(0, ts).UTC()
	if payload.Valid {
		e.Payload = json.RawMessage(payload.String)
	}
	return e, nil
}

// Checkpoint truncates the WAL (used on clean shutdown and before backups).
func (db *DB) Checkpoint() error {
	_, err := db.w.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`)
	return err
}

// Path returns the database file path.
func (db *DB) Path() string { return db.path }

// Backup writes a consistent, compacted copy of the database to dest.
// It runs on the checkpoint connection (a read transaction), so it does not
// block the writer.
func (db *DB) Backup(dest string) error {
	conn := db.ck
	if conn == nil { // read-only handle
		conn = db.w
	}
	// Never touch a file we didn't create: VACUUM INTO refuses existing
	// files, and removing dest on that error would delete the user's file.
	if _, err := os.Lstat(dest); err == nil {
		return fmt.Errorf("backup destination %s already exists", dest)
	}
	if _, err := conn.Exec(`VACUUM INTO ?`, dest); err != nil {
		os.Remove(dest) // partial output from this call
		return err
	}
	return nil
}

func (db *DB) commitCount() int { return int(db.commitsN.Load()) }

// checkpointLoop copies WAL frames into the main database file using
// PASSIVE checkpoints, which never block the writer. When the writer is
// idle, a TRUNCATE checkpoint resets the WAL so it doesn't grow forever.
func (db *DB) checkpointLoop() {
	defer close(db.ckDone)
	t := time.NewTicker(250 * time.Millisecond)
	defer t.Stop()
	lastCommits, idleTicks := -1, 0
	for {
		select {
		case <-db.ckStop:
			return
		case <-t.C:
		}
		var busy, logFrames, done int
		if err := db.ck.QueryRow(`PRAGMA wal_checkpoint(PASSIVE)`).Scan(&busy, &logFrames, &done); err != nil {
			continue
		}
		if c := db.commitCount(); c == lastCommits {
			idleTicks++
		} else {
			lastCommits, idleTicks = c, 0
		}
		if idleTicks == 4 && logFrames > 0 { // ~1s quiet
			_, _ = db.ck.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`)
		}
	}
}

// OpenReadOnly opens any SQLite file read-only (used for control-DB backups).
func OpenReadOnly(path string) (*sql.DB, error) {
	return sql.Open("sqlite3", "file:"+url.PathEscape(path)+"?mode=ro&_busy_timeout=5000")
}

// TicketEvents returns a ticket's events with seq > after, oldest first.
func (db *DB) TicketEvents(ctx context.Context, n uint32, after uint64, limit int) ([]model.Event, error) {
	rows, err := db.r.QueryContext(ctx, `SELECT seq, ts, actor, type, ticket, id, payload FROM events
		WHERE ticket = ? AND seq > ? ORDER BY seq LIMIT ?`, n, after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanEvents(rows)
}

// LookupIdem reads one idempotency record (implements engine.IdemStore).
func (db *DB) LookupIdem(ctx context.Context, key string) (engine.IdemRecord, bool, error) {
	r := engine.IdemRecord{Key: key}
	var at int64
	err := db.r.QueryRowContext(ctx, `SELECT body, at FROM idempotency WHERE key = ?`, key).Scan(&r.Body, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return r, false, nil
	}
	if err != nil {
		return r, false, err
	}
	r.At = time.Unix(0, at)
	return r, true, nil
}
