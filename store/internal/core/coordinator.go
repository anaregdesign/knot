package core

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"time"
)

type Operation [16]byte

func NewOperation() (id Operation, err error) {
	_, err = io.ReadFull(rand.Reader, id[:])
	return id, err
}

type Local interface {
	Sample(context.Context, Key) (Entry, error)
	Reserve(context.Context, Key, uint64) (uint64, error)
	Apply(context.Context, Key, Entry) (uint64, error)
}

type Peer interface {
	Query(context.Context, Operation, Key) (Entry, error)
	Apply(context.Context, Operation, Key, Entry) (uint64, error)
}

type Coordinator struct {
	self    uint32
	local   Local
	peers   []Peer
	timeout time.Duration
	observe func(string, time.Duration)
}

func NewCoordinator(self uint32, local Local, peers []Peer, timeout time.Duration, observe func(string, time.Duration)) (*Coordinator, error) {
	if len(peers) < 1 || len(peers) > MaxMembers || self >= uint32(len(peers)) || local == nil || timeout <= 0 {
		return nil, fmt.Errorf("%w: coordinator configuration", ErrInvalid)
	}
	for i, p := range peers {
		if uint32(i) != self && p == nil {
			return nil, fmt.Errorf("%w: missing peer %d", ErrInvalid, i)
		}
	}
	return &Coordinator{self: self, local: local, peers: append([]Peer(nil), peers...), timeout: timeout, observe: observe}, nil
}

func (c *Coordinator) record(phase string, start time.Time) {
	if c.observe != nil {
		c.observe(phase, time.Since(start))
	}
}

func collect[T any](ctx context.Context, members int, get func(context.Context, int) (T, error)) ([]T, error) {
	type result struct {
		index int
		value T
		err   error
	}
	results := make(chan result, members)
	for i := range members {
		go func() {
			value, err := get(ctx, i)
			results <- result{i, value, err}
		}()
	}
	need := members/2 + 1
	valid := make([]T, 0, need)
	var errs []error
	for remaining := members; len(valid)+remaining >= need; remaining-- {
		select {
		case <-ctx.Done():
			return nil, errors.Join(ErrUnavailable, ctx.Err(), errors.Join(errs...))
		case vote := <-results:
			if vote.err != nil {
				errs = append(errs, fmt.Errorf("replica %d: %w", vote.index, vote.err))
				continue
			}
			valid = append(valid, vote.value)
			if len(valid) == need {
				return valid, nil
			}
		}
	}
	return nil, errors.Join(ErrUnavailable, errors.Join(errs...))
}

func (c *Coordinator) query(ctx context.Context, id Operation, key Key) (Entry, bool, error) {
	defer c.record("query", time.Now())
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	entries, err := collect(ctx, len(c.peers), func(ctx context.Context, i int) (Entry, error) {
		if uint32(i) == c.self {
			return c.local.Sample(ctx, key)
		}
		return c.peers[i].Query(ctx, id, key)
	})
	if err != nil {
		return Entry{}, false, err
	}
	byTag := make(map[uint64]Entry, len(entries))
	best := entries[0]
	for _, e := range entries {
		if previous, ok := byTag[e.Tag]; ok && !previous.Equal(e) {
			return Entry{}, false, ErrConflict
		}
		byTag[e.Tag] = e
		if best.Tag < e.Tag {
			best = e
		}
	}
	return best, len(byTag) == 1, nil
}

func (c *Coordinator) apply(ctx context.Context, id Operation, key Key, entry Entry) error {
	defer c.record("apply", time.Now())
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	_, err := collect(ctx, len(c.peers), func(ctx context.Context, i int) (uint64, error) {
		var floor uint64
		var err error
		if uint32(i) == c.self {
			floor, err = c.local.Apply(ctx, key, entry)
		} else {
			floor, err = c.peers[i].Apply(ctx, id, key, entry)
		}
		if err == nil && floor < entry.Tag {
			err = errors.New("durable tag is below the proposed tag")
		}
		return floor, err
	})
	return err
}

func (c *Coordinator) Read(ctx context.Context, key Key) (Entry, error) {
	if err := key.Validate(); err != nil {
		return Entry{}, err
	}
	id, err := NewOperation()
	if err != nil {
		return Entry{}, err
	}
	best, fast, err := c.query(ctx, id, key)
	if err != nil {
		return Entry{}, err
	}
	if !fast {
		if err := c.apply(ctx, id, key, best); err != nil {
			return Entry{}, err
		}
	}
	return best, nil
}

type MutationError struct {
	Cause   error
	Unknown bool
}

func (m *MutationError) Error() string { return m.Cause.Error() }
func (m *MutationError) Unwrap() error { return m.Cause }

func (c *Coordinator) Mutate(ctx context.Context, key Key, value []byte, present bool) error {
	if err := key.Validate(); err != nil {
		return &MutationError{Cause: err}
	}
	entry := Entry{Tag: 1, Value: value, Present: present}
	if err := entry.Validate(false); err != nil {
		return &MutationError{Cause: err}
	}
	id, err := NewOperation()
	if err != nil {
		return &MutationError{Cause: err}
	}
	best, _, err := c.query(ctx, id, key)
	if err != nil {
		return &MutationError{Cause: err}
	}
	entry.Tag, err = c.local.Reserve(ctx, key, best.Tag)
	if err != nil {
		return &MutationError{Cause: err}
	}
	if err := ctx.Err(); err != nil {
		return &MutationError{Cause: err}
	}
	if err := c.apply(ctx, id, key, entry); err != nil {
		return &MutationError{Cause: err, Unknown: true}
	}
	return nil
}
