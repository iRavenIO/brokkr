// Package alerts tells Odin that something needs a person, and that it no longer does. Odin mails it and shows it.
package alerts

import (
	"context"
	"strings"
	"sync/atomic"

	"github.com/iRavenIO/odin/pkg/logx"
	"github.com/iRavenIO/odin/pkg/queue"
)

// Weakened watches settings that take away a protection while they are on.
type Weakened struct {
	Queue queue.Publisher
	On    func(name string) bool

	settings []*watched
}

type watched struct {
	name string
	// wasOn is set when the setting is seen on, so that one which was on for a moment is told too.
	wasOn atomic.Bool
	told  string
}

// Watch follows a setting. onChange calls what it is given after each change.
func (w *Weakened) Watch(name string, onChange func(name string, f func())) {
	s := &watched{name: name}
	w.settings = append(w.settings, s)
	onChange(name, func() {
		if w.On(name) {
			s.wasOn.Store(true)
		}
	})
}

// Tell raises an alert for each setting that is on or was, and clears it for one that is off. What the queue did not take is
// told at the next call. One goroutine calls it.
func (w *Weakened) Tell(ctx context.Context) {
	for _, s := range w.settings {
		was, on := s.wasOn.Swap(false), w.On(s.name)
		if (on || was) && s.told != "raised" && !w.send(ctx, s, "raised") {
			s.wasOn.Store(true)
			continue
		}
		if !on && s.told != "cleared" {
			w.send(ctx, s, "cleared")
		}
	}
}

func (w *Weakened) send(ctx context.Context, s *watched, what string) bool {
	key := "brokkr.setting.weakened." + strings.ReplaceAll(strings.TrimPrefix(s.name, "brokkr."), ".", "_")
	err := w.Queue.Publish(ctx, "odin.brokkr.alert."+what, queue.Actor{},
		map[string]any{"key": key, "severity": "warning", "data": map[string]any{"setting": s.name}})
	if err != nil {
		logx.Event(ctx, "alerts.not_told", logx.ErrorKind("queue"))
		return false
	}
	s.told = what
	return true
}
