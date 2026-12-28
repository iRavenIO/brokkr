package versions

import (
	"context"
	"sync"
	"time"

	"github.com/iRavenIO/odin/pkg/errs"
)

const (
	// atOnce is how many bundles a copy of the program holds in its memory.
	atOnce = 4
	// longest is how long a caller waits for a place.
	longest = 30 * time.Second
)

// gate lets a few bundles in at a time, and one of each person, so that nobody fills the memory or takes every place.
type gate struct {
	room chan struct{}

	mu     sync.Mutex
	people map[string]*person
}

type person struct {
	turn    chan struct{}
	waiting int
}

func newGate() *gate {
	return &gate{room: make(chan struct{}, atOnce), people: map[string]*person{}}
}

// enter waits for a place. The caller calls leave when the bundle is out of the memory.
func (g *gate) enter(ctx context.Context, user string) (leave func(), err error) {
	ctx, cancel := context.WithTimeout(ctx, longest)
	defer cancel()
	g.mu.Lock()
	p := g.people[user]
	if p == nil {
		p = &person{turn: make(chan struct{}, 1)}
		g.people[user] = p
	}
	p.waiting++
	g.mu.Unlock()
	gone := func() {
		g.mu.Lock()
		defer g.mu.Unlock()
		if p.waiting--; p.waiting == 0 {
			delete(g.people, user)
		}
	}
	if !take(ctx, p.turn) {
		gone()
		return nil, busy(ctx)
	}
	if !take(ctx, g.room) {
		<-p.turn
		gone()
		return nil, busy(ctx)
	}
	return func() {
		<-g.room
		<-p.turn
		gone()
	}, nil
}

func take(ctx context.Context, place chan struct{}) bool {
	select {
	case place <- struct{}{}:
		return true
	case <-ctx.Done():
		return false
	}
}

func busy(ctx context.Context) error {
	if context.Cause(ctx) == context.Canceled {
		return context.Canceled
	}
	return errs.New("publish_busy", map[string]any{"retry_after": int(longest.Seconds())})
}
