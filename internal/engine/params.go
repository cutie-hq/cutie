package engine

import (
	"net/url"
	"strconv"
	"strings"

	"github.com/brendanstennett/quick-ticket/internal/model"
)

// ParseQueryValues parses the shared ticket-query parameters:
// project, status, category, label (repeatable or comma lists), assignee, reporter, parent,
// ready, blocked, leased, order, cursor, limit, fields, and q (full text,
// returned separately because only the server can evaluate it).
func ParseQueryValues(v url.Values) (*Query, string, error) {
	q := &Query{
		Project:    v.Get("project"),
		Statuses:   splitList(v["status"]),
		Categories: splitList(v["category"]),
		Labels:     splitList(v["label"]),
		Assignee:   v.Get("assignee"),
		Reporter:   v.Get("reporter"),
		Parent:     v.Get("parent"),
		Order:      v.Get("order"),
		Cursor:     v.Get("cursor"),
	}
	var err error
	if q.Ready, err = boolParam(v.Get("ready")); err != nil {
		return nil, "", err
	}
	if q.Blocked, err = boolParam(v.Get("blocked")); err != nil {
		return nil, "", err
	}
	if q.Leased, err = boolParam(v.Get("leased")); err != nil {
		return nil, "", err
	}
	if l := v.Get("limit"); l != "" {
		if q.Limit, err = strconv.Atoi(l); err != nil {
			return nil, "", model.Invalid("limit must be a number")
		}
	}
	if q.Fields, err = ParseFields(v.Get("fields")); err != nil {
		return nil, "", err
	}
	if q.Fields&FComments != 0 {
		return nil, "", model.Invalid("comments are only available on single-ticket reads")
	}
	return q, v.Get("q"), nil
}

func splitList(vals []string) []string {
	var out []string
	for _, v := range vals {
		for _, p := range strings.Split(v, ",") {
			if p = strings.TrimSpace(p); p != "" {
				out = append(out, p)
			}
		}
	}
	return out
}

func boolParam(v string) (*bool, error) {
	if v == "" {
		return nil, nil
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return nil, model.Invalid("expected true or false, got %q", v)
	}
	return &b, nil
}
