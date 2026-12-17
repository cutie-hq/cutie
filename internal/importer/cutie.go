package importer

import (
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

// FromCutie reads qt export's JSON lines. Fields are decoded strictly, so
// a file of another shape fails on its first line rather than importing
// half a ticket.
func FromCutie(r io.Reader) ([]Record, error) {
	dec := json.NewDecoder(r)
	var out []Record
	for line := 1; ; line++ {
		var t cutieLine
		dec.DisallowUnknownFields()
		if err := dec.Decode(&t); errors.Is(err, io.EOF) {
			return out, nil
		} else if err != nil {
			return nil, fmt.Errorf("line %d: %w (expected qt export's JSON lines)", line, err)
		}
		prefix, num, err := model.SplitID(t.ID)
		if err != nil || prefix == "" {
			return nil, fmt.Errorf("line %d: id %q is not a ticket id like T-12", line, t.ID)
		}
		if t.Title == "" || t.Status == "" {
			return nil, fmt.Errorf("line %d (%s): no title or status (expected qt export's JSON lines)", line, t.ID)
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
