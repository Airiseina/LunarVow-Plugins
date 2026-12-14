package main

import (
	"context"
	"errors"
	"sync"
	"time"
)

type ticket struct{ ready chan struct{} }
type Queue struct {
	mu         sync.Mutex
	active     bool
	waiting    []*ticket
	lastFinish time.Time
	users      map[string]time.Time
	now        func() time.Time
	sleep      func(context.Context, time.Duration) error
}

func sleepContext(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
func NewQueue() *Queue {
	return &Queue{users: map[string]time.Time{}, now: time.Now, sleep: sleepContext}
}
func (q *Queue) release() { q.mu.Lock(); defer q.mu.Unlock(); q.lastFinish = q.now(); q.next() }
func (q *Queue) next() {
	if len(q.waiting) > 0 {
		t := q.waiting[0]
		q.waiting = q.waiting[1:]
		close(t.ready)
	} else {
		q.active = false
	}
}
func (q *Queue) Do(ctx context.Context, user string, c Config, fn func() error) error {
	q.mu.Lock()
	now := q.now()
	if last, ok := q.users[user]; ok && now.Sub(last) < time.Duration(c.Cooldown)*time.Second {
		q.mu.Unlock()
		return errors.New("查询太快啦，请稍等片刻再试")
	}
	if q.active && len(q.waiting) >= c.MaxQueue {
		q.mu.Unlock()
		return errors.New("查询队列已满，请稍后再试")
	}
	if err := ctx.Err(); err != nil {
		q.mu.Unlock()
		return err
	}
	t := &ticket{make(chan struct{})}
	if q.active {
		q.waiting = append(q.waiting, t)
	} else {
		q.active = true
		close(t.ready)
	}
	// Bound transient cooldown bookkeeping independently of request volume.
	for k, v := range q.users {
		if now.Sub(v) >= 600*time.Second {
			delete(q.users, k)
		}
	}
	if len(q.users) >= 10000 {
		for k := range q.users {
			delete(q.users, k)
			break
		}
	}
	q.users[user] = now
	q.mu.Unlock()
	select {
	case <-ctx.Done():
		q.mu.Lock()
		found := false
		for i, v := range q.waiting {
			if v == t {
				q.waiting = append(q.waiting[:i], q.waiting[i+1:]...)
				found = true
				break
			}
		}
		if !found {
			q.next()
		}
		q.mu.Unlock()
		return ctx.Err()
	case <-t.ready:
	}
	defer q.release()
	q.mu.Lock()
	delay := time.Duration(c.SearchInterval)*time.Second - q.now().Sub(q.lastFinish)
	q.mu.Unlock()
	if delay > 0 {
		if err := q.sleep(ctx, delay); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return fn()
}
