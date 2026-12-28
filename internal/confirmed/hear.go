package confirmed

import (
	"context"
	"encoding/json"
	"time"

	"github.com/iRavenIO/odin/pkg/credential"
	"github.com/iRavenIO/odin/pkg/ids"
	"github.com/iRavenIO/odin/pkg/logx"
	"github.com/iRavenIO/odin/pkg/queue"

	"github.com/iRavenIO/brokkr/internal/domain"
	"github.com/iRavenIO/brokkr/internal/states"
)

const (
	identityJoined = "odin.heimdall.identity.joined"
	roleChanged    = "odin.heimdall.member.role_changed"
	userUpdated    = "odin.heimdall.user.updated"
	userDeleted    = "odin.heimdall.user.deleted"
	ownerChanged   = "odin.heimdall.owner.changed"
	configChanged  = "odin.heimdall.config.changed"
)

// Subjects are what Heimdall tells that can end a confirmation, or cast a doubt on it.
var Subjects = []string{identityJoined, roleChanged, userUpdated, userDeleted, ownerChanged, configChanged}

// Hear handles a message of Heimdall. Each acts only on what is older than itself, so the same message again changes nothing.
func (s *Service) Hear(ctx context.Context, m queue.Message) error {
	var data struct {
		User  string `json:"user"`
		After string `json:"after"`
		Kind  string `json:"kind"`
		By    string `json:"by"`
	}
	when, err := time.Parse(time.RFC3339, m.At)
	if err != nil || json.Unmarshal(m.Data, &data) != nil {
		return unreadable(ctx)
	}
	at, subject := when.UnixMilli(), "odin."+m.Type
	switch subject {
	case configChanged:
		if data.Kind != "provider" {
			return nil
		}
		return s.Store.ProviderChanged(ctx, data.By, at)
	case ownerChanged:
		if !ids.Valid(data.After, "usr") {
			return unreadable(ctx)
		}
		return s.setOwner(ctx, data.After, at)
	}
	if !ids.Valid(data.User, "usr") {
		return unreadable(ctx)
	}
	why := domain.RightLost
	switch subject {
	case identityJoined:
		why = domain.IdentityJoined
	case userDeleted:
	case roleChanged, userUpdated:
		record, found, err := s.User(ctx, data.User)
		if err != nil {
			return err
		}
		role := record.Role
		if subject == roleChanged {
			role = data.After
		}
		if found && states.HoldsRight(role, record.Attrs) {
			return nil
		}
	default:
		return nil
	}
	did, err := s.Store.End(ctx, data.User, why, at)
	if err == nil && did {
		s.tell(ctx, ended, queue.Actor{Kind: credential.Internal}, data.User)
	}
	return err
}

// unreadable is a message that will not become readable, so it is not asked for again.
func unreadable(ctx context.Context) error {
	logx.Event(ctx, "confirmed.message_refused", logx.ErrorKind("envelope"))
	return nil
}
