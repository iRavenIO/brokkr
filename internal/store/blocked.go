package store

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/iRavenIO/odin/pkg/rq"

	"github.com/iRavenIO/brokkr/internal/domain"
)

// uncurrent takes the current version away from the entries where it matches a condition on the version v. The entry
// remembers its number, so that the check of an older one does not make that one current.
func (s *Versions) uncurrent(now int64, condition string, args ...any) rq.Stmt {
	return rq.Stmt{SQL: "UPDATE brokkr_entry SET called_back = MAX(COALESCE(called_back, 0), current), current = NULL, revision = revision + 1," +
		" changed_at = ? WHERE tenant_id = ? AND id IN (SELECT v.entry_id FROM brokkr_version v WHERE " + condition + ")" +
		" AND current = (SELECT v.number FROM brokkr_version v WHERE v.entry_id = brokkr_entry.id AND " + condition + ")",
		Args: slices.Concat([]any{now, s.Tenant}, args, args)}
}

// Withdraw takes a version back that is offered or checked, and gives it as it is stored.
func (s *Versions) Withdraw(ctx context.Context, v domain.Version, by, reason string) (domain.Version, error) {
	now := s.Clock.Now().UnixMilli()
	// As with the check, the step comes last, so a write that is sent twice does not undo what came between.
	const open = "id = ? AND state IN ('offered', 'checked')"
	if _, err := s.DB.Exec(ctx,
		s.uncurrent(now, "v."+open, v.ID),
		rq.Stmt{SQL: "UPDATE brokkr_version SET state = 'withdrawn', called_back_by = ?, called_back_at = ?, reason = ? WHERE tenant_id = ? AND " + open,
			Args: []any{by, now, reason, s.Tenant, v.ID}}); err != nil {
		return v, err
	}
	row, found, err := s.one(ctx, "id = ?", v.ID)
	if err != nil {
		return v, err
	}
	if !found || row.State != domain.Withdrawn || *row.CalledBackBy != by || *row.CalledBackAt != now {
		return v, ErrState
	}
	return row, nil
}

// Block blocks every version that has the files, in every entry, and gives the time that it wrote. Those that are blocked
// already stay as they are.
func (s *Versions) Block(ctx context.Context, digest, by, reason string) (int64, error) {
	now := s.Clock.Now().UnixMilli()
	_, err := s.DB.Exec(ctx,
		s.uncurrent(now, "v.tenant_id = ? AND v.digest = ?", s.Tenant, digest),
		rq.Stmt{SQL: "UPDATE brokkr_version SET state = 'blocked', called_back_by = ?, called_back_at = ?, reason = ?" +
			" WHERE tenant_id = ? AND digest = ? AND state <> 'blocked'",
			Args: []any{by, now, reason, s.Tenant, digest}})
	return now, err
}

// Named is a version with the name of its entry.
type Named struct {
	ID, EntryID, Name string
	Number            int64
}

// BlockedBy gives some of the versions that one call of Block blocked, after an id.
func (s *Versions) BlockedBy(ctx context.Context, digest, by string, at int64, after string, limit int) ([]Named, error) {
	rows, err := s.DB.Query(ctx, rq.Weak, rq.Stmt{SQL: "SELECT v.id, v.entry_id, e.name, v.number FROM brokkr_version v JOIN brokkr_entry e ON e.id = v.entry_id" +
		" WHERE v.tenant_id = ? AND v.digest = ? AND v.state = 'blocked' AND v.called_back_by = ? AND v.called_back_at = ? AND v.id > ? ORDER BY v.id LIMIT ?",
		Args: []any{s.Tenant, digest, by, at, after, limit}})
	if err != nil {
		return nil, err
	}
	var out []Named
	for rows.Next() {
		var n Named
		if err := rows.Scan(&n.ID, &n.EntryID, &n.Name, &n.Number); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, nil
}

// Unblocked gives those of the digests that a version has which is not blocked.
func (s *Versions) Unblocked(ctx context.Context, digests []string) (map[string]bool, error) {
	in, err := json.Marshal(append([]string{}, digests...))
	if err != nil {
		return nil, err
	}
	rows, err := s.DB.Query(ctx, rq.Weak, rq.Stmt{SQL: "SELECT DISTINCT digest FROM brokkr_version WHERE tenant_id = ? AND state <> 'blocked'" +
		" AND digest IN (SELECT value FROM json_each(?))", Args: []any{s.Tenant, string(in)}})
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for rows.Next() {
		var digest string
		if err := rows.Scan(&digest); err != nil {
			return nil, err
		}
		out[digest] = true
	}
	return out, nil
}

// BlockedAfter gives some of the blocked digests after one, in their order, each with what one of its versions says. An empty
// upto is no end.
func (s *Versions) BlockedAfter(ctx context.Context, after, upto string, limit int) ([]Block, error) {
	rows, err := s.DB.Query(ctx, rq.Weak, rq.Stmt{SQL: "SELECT digest, reason, called_back_by, MIN(called_back_at) FROM brokkr_version WHERE tenant_id = ?" +
		" AND state = 'blocked' AND digest > ? AND (? = '' OR digest <= ?) GROUP BY digest ORDER BY digest LIMIT ?",
		Args: []any{s.Tenant, after, upto, upto, limit}})
	if err != nil {
		return nil, err
	}
	var out []Block
	for rows.Next() {
		var b Block
		if err := rows.Scan(&b.Digest, &b.Reason, &b.By, &b.At); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, nil
}

// Blocked counts the blocked digests, and says whether one of them is this one.
func (s *Versions) Blocked(ctx context.Context, digest string) (count int64, this bool, err error) {
	var same int64
	err = s.DB.QueryOne(ctx, rq.Weak, rq.Stmt{SQL: "SELECT COUNT(DISTINCT digest), COUNT(CASE WHEN digest = ? THEN 1 END) FROM brokkr_version" +
		" WHERE tenant_id = ? AND state = 'blocked'", Args: []any{digest, s.Tenant}}, &count, &same)
	return count, same > 0, err
}
