// Package store holds every SQL statement of Brokkr.
package store

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/iRavenIO/odin/pkg/clock"
	"github.com/iRavenIO/odin/pkg/errs"
	"github.com/iRavenIO/odin/pkg/ids"
	"github.com/iRavenIO/odin/pkg/rq"

	"github.com/iRavenIO/brokkr/internal/domain"
)

// Why an entry was not made.
var (
	ErrNameTaken    = errors.New("store: an entry has this name")
	ErrNameTooClose = errors.New("store: an entry has this name but for hyphens")
	ErrFull         = errors.New("store: there are as many entries as there can be")
)

const (
	// keepChanges is far longer than a write is sent again.
	keepChanges = time.Hour
	// clearChanges is how many old notes a change removes. It is more than the one it makes, so they do not pile up.
	clearChanges = 100
)

// Entries are the rows of brokkr_entry.
type Entries struct {
	DB     *rq.DB
	Tenant string
	Clock  clock.Clock

	act *Act
}

// For gives the same rows for the act of an account: a change or a choice writes nothing when the account is not confirmed.
func (s *Entries) For(a Act) *Entries {
	own := *s
	own.act = &a
	return &own
}

const entryColumns = "id, name, kind, owner, titles, keywords, read, current, revision, created_by, created_at, changed_at"

func scanEntry(rows *rq.Rows) (domain.Entry, error) {
	var e domain.Entry
	var titles, keywords, read string
	err := rows.Scan(&e.ID, &e.Name, &e.Kind, &e.Owner, &titles, &keywords, &read, &e.Current, &e.Revision, &e.CreatedBy, &e.CreatedAt, &e.ChangedAt)
	return e, errors.Join(err, json.Unmarshal([]byte(titles), &e.Titles), json.Unmarshal([]byte(keywords), &e.Keywords),
		json.Unmarshal([]byte(read), &e.Read))
}

func (s *Entries) query(ctx context.Context, where string, args ...any) ([]domain.Entry, error) {
	rows, err := s.DB.Query(ctx, rq.Weak, rq.Stmt{SQL: "SELECT " + entryColumns + " FROM brokkr_entry WHERE tenant_id = ? AND " + where,
		Args: append([]any{s.Tenant}, args...)})
	if err != nil {
		return nil, err
	}
	out := make([]domain.Entry, 0, rows.Len())
	for rows.Next() {
		e, err := scanEntry(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, nil
}

func (s *Entries) one(ctx context.Context, where string, args ...any) (domain.Entry, bool, error) {
	found, err := s.query(ctx, where, args...)
	if err != nil || len(found) == 0 {
		return domain.Entry{}, false, err
	}
	return found[0], true, nil
}

// ByName gives the entry with a name, or false.
func (s *Entries) ByName(ctx context.Context, name string) (domain.Entry, bool, error) {
	return s.one(ctx, "name = ?", name)
}

// List gives entries after a name, in the order of the names: those of one owner, or all without an owner.
func (s *Entries) List(ctx context.Context, owner, after string, limit int) ([]domain.Entry, error) {
	return s.query(ctx, "name > ? AND (? = '' OR owner = ?) ORDER BY name LIMIT ?", after, owner, owner, limit)
}

// Names gives every name: those of one owner, or all without an owner.
func (s *Entries) Names(ctx context.Context, owner string) ([]string, error) {
	rows, err := s.DB.Query(ctx, rq.Weak, rq.Stmt{SQL: "SELECT name FROM brokkr_entry WHERE tenant_id = ? AND (? = '' OR owner = ?) ORDER BY name",
		Args: []any{s.Tenant, owner, owner}})
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, rows.Len())
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		out = append(out, name)
	}
	return out, nil
}

// OfGroup gives some of the entries that the people of a group may see, or none when there are none.
func (s *Entries) OfGroup(ctx context.Context, group string, limit int) ([]domain.Entry, error) {
	return s.query(ctx, "json_type(read) = 'array' AND EXISTS (SELECT 1 FROM json_each(brokkr_entry.read) WHERE value = ?) ORDER BY name LIMIT ?",
		group, limit)
}

// texts are the columns that hold JSON.
func texts(e domain.Entry) (titles, keywords, read string, err error) {
	t, err1 := json.Marshal(e.Titles)
	k, err2 := json.Marshal(append([]string{}, e.Keywords...))
	r, err3 := json.Marshal(e.Read)
	return string(t), string(k), string(r), errors.Join(err1, err2, err3)
}

// Add makes an entry and gives it as it is stored. A second try with the same id finds the first.
func (s *Entries) Add(ctx context.Context, e domain.Entry) (domain.Entry, error) {
	titles, keywords, read, err := texts(e)
	if err != nil {
		return e, err
	}
	now := s.Clock.Now().UnixMilli()
	_, failed := s.DB.Exec(ctx, rq.Stmt{SQL: "INSERT INTO brokkr_entry (id, name, name_key, kind, owner, titles, keywords, read, tenant_id, created_by," +
		" created_at, changed_at) SELECT ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ? WHERE (SELECT COUNT(*) FROM brokkr_entry WHERE tenant_id = ?) < ?",
		Args: []any{e.ID, e.Name, domain.NameKey(e.Name), e.Kind, e.Owner, titles, keywords, read, s.Tenant, e.CreatedBy, now, now,
			s.Tenant, domain.MaxEntries}})
	if failed != nil && !rq.IsConstraint(failed) {
		return e, failed
	}
	// The row itself says what happened, also when the answer to the write was lost.
	same, found, err := s.one(ctx, "name_key = ?", domain.NameKey(e.Name))
	switch {
	case err != nil:
		return e, err
	case !found && failed != nil:
		return e, failed
	case !found:
		return e, ErrFull
	case same.ID == e.ID:
		return same, nil
	case same.Name == e.Name:
		return e, ErrNameTaken
	}
	return e, ErrNameTooClose
}

// write sets columns of the entry that meets a condition, and says whether it did. The change is noted in the same transaction
// and under the same condition. So a write that is sent twice changes nothing the second time, and the note says that the first
// was stored, also below a newer change. The condition holds the revision that was read.
func (s *Entries) write(ctx context.Context, at int64, set string, values []any, condition string, args ...any) (bool, error) {
	id := ids.New("bkc")
	allowed, act := s.act.allowed(s.Tenant)
	where := " WHERE tenant_id = ? AND " + condition + " AND " + allowed
	args = slices.Concat([]any{s.Tenant}, args, act)
	done, err := s.DB.Exec(ctx,
		rq.Stmt{SQL: "INSERT INTO brokkr_entry_change (id, entry_id, at, tenant_id) SELECT ?, id, ?, tenant_id FROM brokkr_entry" + where,
			Args: append([]any{id, at}, args...)},
		rq.Stmt{SQL: "UPDATE brokkr_entry SET " + set + ", changed_at = ?, revision = revision + 1" + where, Args: slices.Concat(values, []any{at}, args)},
		rq.Stmt{SQL: "DELETE FROM brokkr_entry_change WHERE id IN (SELECT id FROM brokkr_entry_change WHERE tenant_id = ? AND at < ? ORDER BY at LIMIT ?)",
			Args: []any{s.Tenant, at - keepChanges.Milliseconds(), clearChanges}})
	if err != nil || done[1].RowsAffected > 0 {
		return err == nil, err
	}
	var n int64
	err = s.DB.QueryOne(ctx, rq.Weak, rq.Stmt{SQL: "SELECT COUNT(*) FROM brokkr_entry_change WHERE id = ?", Args: []any{id}}, &n)
	return n > 0, err
}

// Change writes what can change of an entry, if nobody changed it since it was read. It gives the entry as it is stored now,
// which may be the work of somebody who came later, and false when somebody was faster and nothing was written.
func (s *Entries) Change(ctx context.Context, e domain.Entry) (domain.Entry, bool, error) {
	titles, keywords, read, err := texts(e)
	if err != nil {
		return e, false, err
	}
	at := s.Clock.Now().UnixMilli()
	stored, err := s.write(ctx, at, "titles = ?, keywords = ?, read = ?, owner = ?", []any{titles, keywords, read, e.Owner},
		"id = ? AND revision = ?", e.ID, e.Revision)
	if err != nil {
		return e, false, err
	}
	if !stored {
		if err := isAllowed(ctx, s.DB, s.Tenant, s.act); err != nil {
			return e, false, err
		}
	}
	now, found, err := s.one(ctx, "id = ?", e.ID)
	if err != nil {
		return e, false, err
	}
	if !found {
		return e, false, errs.New("not_found")
	}
	return now, stored, nil
}

// Current gives the current version of an entry as it is now, or nil.
func (s *Entries) Current(ctx context.Context, id string) (*int64, error) {
	e, _, err := s.one(ctx, "id = ?", id)
	return e.Current, err
}

// Choose makes a version the current one if it is in one of the states when the write comes and nobody changed the entry since
// it was read. It gives the entry as it is stored now, which may be the work of somebody who came later, and says whether this
// choice was stored. The choice of the version that is current already stores nothing.
func (s *Entries) Choose(ctx context.Context, e domain.Entry, number int64, states []string) (domain.Entry, bool, error) {
	in, err := json.Marshal(states)
	if err != nil {
		return e, false, err
	}
	stored, err := s.write(ctx, s.Clock.Now().UnixMilli(), "current = ?", []any{number}, "id = ? AND revision = ? AND current IS NOT ?"+
		" AND EXISTS (SELECT 1 FROM brokkr_version WHERE entry_id = ? AND number = ? AND state IN (SELECT value FROM json_each(?)))",
		e.ID, e.Revision, number, e.ID, number, string(in))
	if err != nil {
		return e, false, err
	}
	now, found, err := s.one(ctx, "id = ?", e.ID)
	if err == nil && !found {
		err = errs.New("not_found")
	}
	if err == nil && !stored && (now.Current == nil || *now.Current != number) {
		err = isAllowed(ctx, s.DB, s.Tenant, s.act)
	}
	return now, stored, err
}
