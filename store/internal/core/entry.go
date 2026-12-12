package core

import (
	"bytes"
	"errors"
	"fmt"

	"github.com/anaregdesign/knot/internal/contract"
)

const (
	MaxKeyspace = contract.MaxKeyspace
	MaxKey      = contract.MaxKey
	MaxValue    = contract.MaxValue
	MaxMessage  = contract.MaxMessage
	MaxMembers  = 31
)

var (
	ErrInvalid     = contract.ErrInvalid
	ErrCapacity    = contract.ErrCapacity
	ErrUnavailable = errors.New("Knot unavailable")
	ErrConflict    = errors.New("one tag has conflicting states")
)

type Key struct {
	Space string
	Bytes []byte
}

func (k Key) Validate() error {
	return contract.CheckKey(k.Space, k.Bytes)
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
	return contract.CheckValue(e.Value)
}

func (e Entry) Equal(other Entry) bool {
	return e.Tag == other.Tag && e.Present == other.Present && bytes.Equal(e.Value, other.Value)
}
