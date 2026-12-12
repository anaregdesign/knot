package core

import (
	"bytes"
	"errors"
	"fmt"
	"unicode/utf8"
)

const (
	MaxKeyspace = 255
	MaxKey      = 64 << 10
	MaxValue    = 1 << 20
	MaxMessage  = 2 << 20
	MaxMembers  = 31
)

var (
	ErrInvalid     = errors.New("invalid Knot input")
	ErrCapacity    = errors.New("Knot capacity exceeded")
	ErrUnavailable = errors.New("Knot unavailable")
	ErrConflict    = errors.New("one tag has conflicting states")
)

type Key struct {
	Space string
	Bytes []byte
}

func (k Key) Validate() error {
	if k.Space == "" || !utf8.ValidString(k.Space) {
		return fmt.Errorf("%w: Keyspace must be nonempty UTF-8", ErrInvalid)
	}
	if len(k.Space) > MaxKeyspace || len(k.Bytes) > MaxKey {
		return fmt.Errorf("%w: Keyspace or key exceeds its byte limit", ErrCapacity)
	}
	return nil
}

type Entry struct {
	Tag     uint64
	Value   []byte
	Present bool
}

func (e Entry) Validate(allowInitial bool) error {
	if e.Tag == 0 && (!allowInitial || e.Present) || !e.Present && len(e.Value) != 0 {
		return fmt.Errorf("%w: invalid entry tag or state", ErrInvalid)
	}
	if len(e.Value) > MaxValue {
		return fmt.Errorf("%w: value exceeds its byte limit", ErrCapacity)
	}
	return nil
}

func (e Entry) Equal(other Entry) bool {
	return e.Tag == other.Tag && e.Present == other.Present && bytes.Equal(e.Value, other.Value)
}
