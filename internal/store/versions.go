package store

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/iRavenIO/odin/pkg/clock"
	"github.com/iRavenIO/odin/pkg/rq"

	"github.com/iRavenIO/brokkr/internal/domain"
)

// ErrManyVersions is why a version was not made.
var ErrManyVersions = errors.New("store: the entry has as many versions as there can be")

// Versions are the rows of brokkr_version.
type Versions struct {
	DB     *rq.DB
	Tenant string
	Clock  clock.Clock
}

const versionColumns = "id, entry_id, number, digest, files, bytes, label, agent_description, file_list, facts, origin, state, publisher, offered_at"

func (s *Versions) one(ctx context.Context, where string, args ...any) (domain.Version, bool, error) {
	var v domain.Version
	rows, err := s.DB.Query(ctx, rq.Weak, rq.Stmt{SQL: "SELECT " + versionColumns + " FROM brokkr_version WHERE tenant_id = ? AND " + where,
		Args: append([]any{s.Tenant}, args...)})
	if err != nil || !rows.Next() {
		return v, false, err
	}
	var facts, origin string
	err = rows.Scan(&v.ID, &v.EntryID, &v.Number, &v.Digest, &v.Files, &v.Bytes, &v.Label, &v.AgentDescription, &v.List, &facts, &origin,
		&v.State, &v.Publisher, &v.OfferedAt)
	v.Facts = json.RawMessage(facts)
	return v, err == nil, errors.Join(err, json.Unmarshal([]byte(origin), &v.Origin))
}

// ByNumber gives a version of an entry, or false.
func (s *Versions) ByNumber(ctx context.Context, entry string, number int64) (domain.Version, bool, error) {
	return s.one(ctx, "entry_id = ? AND number = ?", entry, number)
}

// ByDigest gives the version of an entry that has these files, or false.
func (s *Versions) ByDigest(ctx context.Context, entry, digest string) (domain.Version, bool, error) {
	return s.one(ctx, "entry_id = ? AND digest = ?", entry, digest)
}

// Of gives what the rules on reading need of the versions with these files, in whatever entry: the state and the publisher.
func (s *Versions) Of(ctx context.Context, digest string) ([]domain.Version, error) {
	rows, err := s.DB.Query(ctx, rq.Weak, rq.Stmt{SQL: "SELECT DISTINCT state, publisher FROM brokkr_version WHERE tenant_id = ? AND digest = ?",
		Args: []any{s.Tenant, digest}})
	if err != nil {
		return nil, err
	}
	var out []domain.Version
	for rows.Next() {
		v := domain.Version{Digest: digest}
		if err := rows.Scan(&v.State, &v.Publisher); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

// Full says whether the entry takes no more versions.
func (s *Versions) Full(ctx context.Context, entry string) (bool, error) {
	var n int64
	err := s.DB.QueryOne(ctx, rq.Weak, rq.Stmt{SQL: "SELECT COUNT(*) FROM brokkr_version WHERE entry_id = ?", Args: []any{entry}}, &n)
	return n >= domain.MaxVersions, err
}

// Add offers a version under the next number and gives it as it is stored. When the entry has these files already, it gives
// that version and false.
func (s *Versions) Add(ctx context.Context, v domain.Version) (domain.Version, bool, error) {
	origin, err := json.Marshal(v.Origin)
	if err != nil {
		return v, false, err
	}
	_, failed := s.DB.Exec(ctx, rq.Stmt{SQL: "INSERT INTO brokkr_version (" + versionColumns + ", tenant_id)" +
		" SELECT ?, ?, (SELECT COALESCE(MAX(number), 0) + 1 FROM brokkr_version WHERE entry_id = ?), ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?" +
		" WHERE (SELECT COUNT(*) FROM brokkr_version WHERE entry_id = ?) < ?",
		Args: []any{v.ID, v.EntryID, v.EntryID, v.Digest, v.Files, v.Bytes, v.Label, v.AgentDescription, v.List, string(v.Facts), string(origin),
			domain.Offered, v.Publisher, s.Clock.Now().UnixMilli(), s.Tenant, v.EntryID, domain.MaxVersions}})
	if failed != nil && !rq.IsConstraint(failed) {
		return v, false, failed
	}
	// The row itself says what happened, also when the write was sent twice.
	now, found, err := s.ByDigest(ctx, v.EntryID, v.Digest)
	switch {
	case err != nil:
		return v, false, err
	case found:
		return now, now.ID == v.ID, nil
	case failed != nil:
		return v, false, failed
	}
	return v, false, ErrManyVersions
}
