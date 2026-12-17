package engine

import (
	"bytes"
	"encoding/json"
	"fmt"
	"time"

	"github.com/cutie-hq/cutie/internal/model"
)

// BatchOp is one operation in an atomic batch. Fields are flattened so a
// batch reads naturally:
//
//	{"op":"create","ref":"$a","title":"Token store"}
//	{"op":"update","id":"$a","add_labels":["area:auth"]}
//	{"op":"complete","id":"T-12"}
type BatchOp struct {
	Op      string
	ID      string
	Create  *CreateInput
	Update  *UpdateInput
	Comment string
	Outcome string     // comment: "" or the stage's result (passed, failed)
	Author  string     // comment: an import's original author (admin only)
	At      *time.Time // comment: an import's original time (admin only)
	To      string     // advance: target status (empty = next)
	Hold    bool       // advance: keep the caller's lease in the new status
}

// The wire shapes of each op, decoded strictly (and documented in the
// OpenAPI spec from these types).
type (
	BatchCreateOp struct {
		Op string `json:"op" enum:"create"`
		CreateInput
	}
	BatchUpdateOp struct {
		Op string `json:"op" enum:"update"`
		ID string `json:"id" jsonschema:"ticket id or a $ref from an earlier create"`
		UpdateInput
	}
	BatchCommentOp struct {
		Op        string     `json:"op" enum:"comment"`
		ID        string     `json:"id" jsonschema:"ticket id or a $ref from an earlier create"`
		Body      string     `json:"body"`
		Outcome   string     `json:"outcome,omitempty" enum:"passed,failed" jsonschema:"optional: marks this comment as the author's stage result (passed or failed), so a stage can report and hand off in one batch; omit for an ordinary comment"`
		Author    string     `json:"author,omitempty" jsonschema:"admin only, for imports: the original author (default: you); need not be a member"`
		CreatedAt *time.Time `json:"created_at,omitempty" jsonschema:"admin only, for imports: the original time (default: now); not in the future"`
	}
	BatchIDOp struct {
		Op string `json:"op" enum:"complete,release"`
		ID string `json:"id" jsonschema:"ticket id or a $ref from an earlier create"`
	}
	BatchAdvanceOp struct {
		Op   string `json:"op" enum:"advance"`
		ID   string `json:"id" jsonschema:"ticket id or a $ref from an earlier create"`
		To   string `json:"to,omitempty" jsonschema:"target status (default: the next status in order)"`
		Hold bool   `json:"hold,omitempty" jsonschema:"keep your lease in the new status (you must hold it); default: the move releases it"`
	}
)

func (o *BatchOp) UnmarshalJSON(b []byte) error {
	var head struct {
		Op string `json:"op"`
	}
	if err := json.Unmarshal(b, &head); err != nil {
		return err
	}
	o.Op = head.Op
	// Decode strictly so typos ("depends" for "depends_on") are rejected.
	strict := func(v any) error {
		dec := json.NewDecoder(bytes.NewReader(b))
		dec.DisallowUnknownFields()
		if err := dec.Decode(v); err != nil {
			return fmt.Errorf("op %q: %w", head.Op, err)
		}
		return nil
	}
	switch head.Op {
	case "create":
		var v BatchCreateOp
		if err := strict(&v); err != nil {
			return err
		}
		o.Create = &v.CreateInput
	case "update":
		var v BatchUpdateOp
		if err := strict(&v); err != nil {
			return err
		}
		o.ID, o.Update = v.ID, &v.UpdateInput
	case "comment":
		var v BatchCommentOp
		if err := strict(&v); err != nil {
			return err
		}
		o.ID, o.Comment, o.Outcome, o.Author, o.At = v.ID, v.Body, v.Outcome, v.Author, v.CreatedAt
	case "complete", "release":
		var v BatchIDOp
		if err := strict(&v); err != nil {
			return err
		}
		o.ID = v.ID
	case "advance":
		var v BatchAdvanceOp
		if err := strict(&v); err != nil {
			return err
		}
		o.ID, o.To, o.Hold = v.ID, v.To, v.Hold
	default:
		return fmt.Errorf("unknown op %q (create, update, comment, complete, advance, release)", head.Op)
	}
	return nil
}

type BatchResult struct {
	Refs    map[string]string `json:"refs,omitempty"`
	Results []any             `json:"results"`
}

// Batch applies ops atomically: if any op fails, none take effect.
// Temp refs ($name) defined by creates resolve in later ops.
func (tx *Tx) Batch(ops []BatchOp) (*BatchResult, error) {
	if len(ops) == 0 || len(ops) > MaxBatchOps {
		return nil, model.Invalid("batch must have 1-%d ops", MaxBatchOps)
	}
	r := refs{}
	out := &BatchResult{Results: make([]any, 0, len(ops))}
	for i, op := range ops {
		res, err := tx.batchOp(r, &op)
		if err != nil {
			if me, ok := err.(*model.Error); ok {
				return nil, me.With("op_index", i)
			}
			return nil, err
		}
		out.Results = append(out.Results, res)
	}
	if len(r) > 0 {
		out.Refs = make(map[string]string, len(r))
		for k, n := range r {
			out.Refs[k] = tx.s.id(n)
		}
	}
	return out, nil
}

func (tx *Tx) batchOp(r refs, op *BatchOp) (any, error) {
	if op.Op == "create" {
		t, err := tx.create(r, op.Create)
		if err != nil {
			return nil, err
		}
		return &WriteResult{ID: tx.s.id(t.N), Version: t.Version}, nil
	}
	if op.ID == "" {
		return nil, model.Invalid("op %q needs an id", op.Op)
	}
	n, err := tx.resolve(r, op.ID)
	if err != nil {
		return nil, err
	}
	switch op.Op {
	case "update":
		return tx.update(r, n, op.Update)
	case "comment":
		return tx.CommentAs(n, op.Comment, op.Outcome, op.Author, op.At)
	case "complete":
		return tx.Complete(n, nil)
	case "advance":
		return tx.Advance(n, op.To, nil, op.Hold)
	case "release":
		return tx.Release(n)
	}
	return nil, model.Invalid("unknown op %q", op.Op)
}

// ParseTTL parses a lease TTL given as seconds or a Go duration string.
func ParseTTL(raw json.RawMessage) (time.Duration, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return 0, nil
	}
	var secs float64
	if err := json.Unmarshal(raw, &secs); err == nil {
		return time.Duration(secs * float64(time.Second)), nil
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return 0, model.Invalid("ttl must be seconds or a duration like \"10m\"")
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return 0, model.Invalid("ttl must be seconds or a duration like \"10m\"")
	}
	return d, nil
}
