package importer

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/cutie-hq/cutie/internal/model"
)

// cutieLine is one line of qt export's JSON lines (the export reference
// documents it). Computed fields (ready, blocked_by, ...) are never in it.
type cutieLine struct {
	ID         string            `json:"id"`
	Title      string            `json:"title"`
	Body       string            `json:"body"`
	Status     string            `json:"status"`
	Category   string            `json:"category"`
	Priority   *int              `json:"priority"`
	Assignee   string            `json:"assignee"`
	Reporter   string            `json:"reporter"`
	Labels     []string          `json:"labels"`
	Parent     string            `json:"parent"`
	DependsOn  []string          `json:"depends_on"`
	Links      []cutieLink       `json:"links"`
	Meta       json.RawMessage   `json:"meta"`
	CreatedAt  time.Time         `json:"created_at"`
	UpdatedAt  time.Time         `json:"updated_at"`
	Comments   []cutieComment    `json:"comments"`
	Attachment []json.RawMessage `json:"attachments"` // metadata; counted, not imported
}

type cutieLink struct {
	Type string `json:"type"`
	ID   string `json:"id"`
	URL  string `json:"url"`
}

type cutieComment struct {
	ID        uint64    `json:"id"`
	Author    string    `json:"author"`
	Body      string    `json:"body"`
	Outcome   string    `json:"outcome"`
	CreatedAt time.Time `json:"created_at"`
}

// FromCutie reads cutie's JSON lines: qt export's output, or a file an
// agent or script writes (the Import guide's input contract). Only id and
// title are required; everything else has a default (see Run). Fields are
// decoded strictly, so a typo or a file of another shape fails on its line
// rather than importing half a ticket.
func FromCutie(r io.Reader) ([]Record, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var out []Record
	line, seen := 1, 0
	for {
		// line is the physical line the next value starts on, so blank
		// lines count.
		rest := data[dec.InputOffset():]
		start := len(data) - len(bytes.TrimLeft(rest, " \t\r\n"))
		line += bytes.Count(data[seen:start], []byte("\n"))
		seen = start
		var t cutieLine
		if err := dec.Decode(&t); errors.Is(err, io.EOF) {
			return out, nil
		} else if err != nil {
			return nil, fmt.Errorf("line %d: %w (expected cutie's JSON lines: see the Import guide)", line, err)
		}
		prefix, num, err := model.SplitID(t.ID)
		if err != nil || prefix == "" {
			return nil, fmt.Errorf("line %d: id %q is not a ticket id like T-12", line, t.ID)
		}
		if t.Title == "" {
			return nil, fmt.Errorf("line %d (%s): no title", line, t.ID)
		}
		if t.Priority != nil && (*t.Priority < 0 || *t.Priority > 3) {
			return nil, fmt.Errorf("line %d (%s): priority %d (0-3, 0 most urgent)", line, t.ID, *t.Priority)
		}
		switch t.Category {
		case "", "todo", "active", "done", "cancelled":
		default:
			return nil, fmt.Errorf("line %d (%s): category %q (todo, active, done or cancelled)", line, t.ID, t.Category)
		}
		for i, c := range t.Comments {
			if c.Body == "" {
				return nil, fmt.Errorf("line %d (%s): comment %d has no body", line, t.ID, i+1)
			}
		}
		rec := Record{ID: t.ID, Num: num, Project: prefix, Title: t.Title, Body: t.Body,
			Status: t.Status, Category: t.Category, Priority: t.Priority, Assignee: t.Assignee,
			Reporter: t.Reporter, Labels: t.Labels, Parent: t.Parent, DependsOn: t.DependsOn,
			Meta: t.Meta, CreatedAt: t.CreatedAt, Attachments: len(t.Attachment)}
		for _, l := range t.Links {
			rec.Links = append(rec.Links, Link(l))
		}
		for _, c := range t.Comments {
			rec.Comments = append(rec.Comments, Comment{Author: c.Author, Body: c.Body, Outcome: c.Outcome, CreatedAt: c.CreatedAt})
		}
		out = append(out, rec)
	}
}
