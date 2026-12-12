package contract

import (
	"errors"
	"fmt"
	"unicode/utf8"
)

const (
	MaxKeyspace = 255
	MaxKey      = 64 << 10
	MaxValue    = 1 << 20
	MaxMessage  = 2 << 20
)

var (
	ErrInvalid  = errors.New("invalid Knot input")
	ErrCapacity = errors.New("Knot capacity exceeded")
)

func CheckKey(space string, key []byte) error {
	if space == "" || !utf8.ValidString(space) {
		return fmt.Errorf("%w: Keyspace must be nonempty UTF-8", ErrInvalid)
	}
	if len(space) > MaxKeyspace || len(key) > MaxKey {
		return fmt.Errorf("%w: Keyspace or key exceeds its byte limit", ErrCapacity)
	}
	return nil
}

func CheckValue(value []byte) error {
	if len(value) > MaxValue {
		return fmt.Errorf("%w: value exceeds its byte limit", ErrCapacity)
	}
	return nil
}
