package core

import "math"

func NextTag(member uint32, members int, observed, reserved uint64) (round, tag uint64, err error) {
	if members < 1 || members > MaxMembers || member >= uint32(members) {
		return 0, 0, ErrInvalid
	}
	n, offset := uint64(members), uint64(member)+1
	base := max(observed/n, reserved)
	if base >= (math.MaxUint64-offset)/n {
		return 0, 0, ErrCapacity
	}
	round = base + 1
	return round, round*n + offset, nil
}
