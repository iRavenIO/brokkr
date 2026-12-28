package alerts

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/iRavenIO/odin/pkg/queue"
)

type told struct {
	away bool
	all  []string
}

func (q *told) Publish(_ context.Context, subject string, _ queue.Actor, data any) error {
	if q.away {
		return errors.New("away")
	}
	b, err := json.Marshal(data)
	if err != nil {
		return err
	}
	var in struct {
		Key      string            `json:"key"`
		Severity string            `json:"severity"`
		Data     map[string]string `json:"data"`
	}
	if err := json.Unmarshal(b, &in); err != nil {
		return err
	}
	if in.Severity != "warning" || in.Data["setting"] == "" {
		return errors.New("not an alert")
	}
	q.all = append(q.all, strings.TrimPrefix(subject, "odin.brokkr.alert.")+" "+in.Key)
	return nil
}

func TestWeakened(t *testing.T) {
	on, q := false, &told{}
	var change func()
	w := &Weakened{Queue: q, On: func(string) bool { return on }}
	w.Watch("brokkr.check.self", func(_ string, f func()) { change = f })
	const key = "brokkr.setting.weakened.check_self"
	step := func(want ...string) {
		t.Helper()
		q.all = nil
		w.Tell(t.Context())
		require.Equal(t, want, q.all)
	}
	set := func(to bool) { on = to; change() }

	step("cleared " + key)
	step()
	set(true)
	step("raised " + key)
	step()
	set(false)
	step("cleared " + key)
	step()
	// On for a moment, between two looks.
	set(true)
	set(false)
	step("raised "+key, "cleared "+key)

	q.away = true
	set(true)
	set(false)
	step()
	q.away = false
	step("raised "+key, "cleared "+key)
}

func TestWeakened_OnAtTheStart(t *testing.T) {
	q := &told{}
	w := &Weakened{Queue: q, On: func(string) bool { return true }}
	w.Watch("brokkr.install.unchecked", func(string, func()) {})
	w.Tell(t.Context())
	w.Tell(t.Context())
	require.Equal(t, []string{"raised brokkr.setting.weakened.install_unchecked"}, q.all)
}
