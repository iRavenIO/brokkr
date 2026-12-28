package alerts

import (
	"context"
	"encoding/json"
	"time"

	"github.com/iRavenIO/odin/pkg/cache"
	"github.com/iRavenIO/odin/pkg/ids"
	"github.com/iRavenIO/odin/pkg/logx"
	"github.com/iRavenIO/odin/pkg/queue"
)

// The subjects on which Heimdall tells of a changed role, and of an account that somebody can now also reach through a provider.
const (
	RoleChanged    = "odin.heimdall.member.role_changed"
	IdentityJoined = "odin.heimdall.identity.joined"
)

// rememberFor is longer than the queue gives a message again.
const rememberFor = 48 * time.Hour

// Checkers tells the owner of each new way to be the second person: a user who gets a role that checks, and an identity that
// is joined to one who has it.
type Checkers struct {
	Queue queue.Publisher
	Cache cache.Client
}

// Hear handles a message of Heimdall. The same message twice raises one alert.
func (k *Checkers) Hear(ctx context.Context, m queue.Message) error {
	var data struct {
		User   string `json:"user"`
		Before string `json:"before"`
		After  string `json:"after"`
		Role   string `json:"role"`
	}
	if json.Unmarshal(m.Data, &data) != nil || !ids.Valid(data.User, "usr") {
		// It will not become readable, so it is not asked for again.
		logx.Event(ctx, "alerts.message_refused", logx.ErrorKind("user"))
		return nil
	}
	checks := func(role string) bool { return role == "admin" || role == "owner" }
	reason := "role"
	switch "odin." + m.Type {
	case RoleChanged:
		if !checks(data.After) || data.After == data.Before {
			return nil
		}
	case IdentityJoined:
		if !checks(data.Role) {
			return nil
		}
		reason = "identity"
	default:
		return nil
	}
	told := cache.Key("brokkr", "told", m.ID)
	_, found, err := k.Cache.Get(ctx, told)
	if err != nil || found {
		return err
	}
	if err := tell(ctx, k.Queue, "raised", "brokkr.checker.changed", "warning", map[string]any{"user": data.User, "reason": reason}); err != nil {
		return err
	}
	return k.Cache.Set(ctx, told, "1", rememberFor)
}
