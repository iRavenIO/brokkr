package alerts

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/iRavenIO/odin/pkg/clock"
	"github.com/iRavenIO/odin/pkg/ids"
	"github.com/iRavenIO/odin/pkg/queue"
	"github.com/iRavenIO/odin/pkg/testkit"
)

func TestCheckers_EachNewWayToCheck(t *testing.T) {
	at := testkit.Clock(clock.System{}.Now())
	q := testkit.Queue("tnt_1", at)
	k := &Checkers{Queue: q, Cache: testkit.Cache(at)}
	const raised = "odin.brokkr.alert.raised"
	user := ids.New("usr")
	hear := func(id, subject string, data map[string]string) error {
		b, err := json.Marshal(data)
		require.NoError(t, err)
		return k.Hear(t.Context(), queue.Message{ID: id, Type: subject[len("odin."):], Data: b})
	}
	for id, c := range map[string]struct {
		subject string
		data    map[string]string
	}{
		"evt_1": {RoleChanged, map[string]string{"user": user, "before": "admin", "after": "developer"}},
		"evt_2": {RoleChanged, map[string]string{"user": user, "before": "admin", "after": ""}},
		"evt_3": {RoleChanged, map[string]string{"user": user, "before": "admin", "after": "admin"}},
		"evt_4": {IdentityJoined, map[string]string{"user": user, "role": ""}},
		"evt_5": {IdentityJoined, map[string]string{"user": user, "role": "reader"}},
		"evt_6": {RoleChanged, map[string]string{"user": "somebody", "after": "admin"}},
		"evt_7": {"odin.heimdall.member.changed", map[string]string{"user": user, "role": "admin"}},
	} {
		require.NoError(t, hear(id, c.subject, c.data))
		require.Empty(t, q.Sent(raised), id)
	}

	q.SetDown(true)
	joined := map[string]string{"user": user, "provider": "x", "role": "owner"}
	require.Error(t, hear("evt_8", IdentityJoined, joined), "it has to come again")
	q.SetDown(false)
	for range 2 {
		require.NoError(t, hear("evt_8", IdentityJoined, joined))
		require.Len(t, q.Sent(raised), 1)
	}
	for range 2 {
		require.NoError(t, hear("evt_9", RoleChanged, map[string]string{"user": user, "before": "", "after": "admin"}))
		require.Len(t, q.Sent(raised), 2)
	}
}

func TestState(t *testing.T) {
	at := testkit.Clock(clock.System{}.Now())
	q := testkit.Queue("tnt_1", at)
	s := &State{Queue: q, Key: "brokkr.blocked.many", Severity: "warning"}
	count := func(raised, cleared int) {
		t.Helper()
		require.Len(t, q.Sent("odin.brokkr.alert.raised"), raised)
		require.Len(t, q.Sent("odin.brokkr.alert.cleared"), cleared)
	}
	s.Say(t.Context(), true, nil)
	s.Say(t.Context(), true, nil)
	count(1, 0)
	q.SetDown(true)
	s.Say(t.Context(), false, nil)
	q.SetDown(false)
	s.Say(t.Context(), false, nil)
	s.Say(t.Context(), false, nil)
	count(1, 1)
}
