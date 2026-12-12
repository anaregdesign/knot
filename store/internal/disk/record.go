package disk

import (
	"encoding/binary"
	"fmt"

	"github.com/anaregdesign/knot/store/internal/core"
)

const (
	entryClass       byte = 1
	reservationClass byte = 2
	engineOverhead        = 64
	maxRecord             = 2 << 20
)

func recordKey(class byte, key core.Key) []byte {
	dst := make([]byte, 0, 2+len(key.Space)+len(key.Bytes))
	dst = append(dst, class, byte(len(key.Space)))
	dst = append(dst, key.Space...)
	return append(dst, key.Bytes...)
}

func decodeEntryKey(raw []byte) (core.Key, error) {
	if len(raw) < 2 || raw[0] != entryClass || 2+int(raw[1]) > len(raw) {
		return core.Key{}, fmt.Errorf("%w: malformed entry key", core.ErrInvalid)
	}
	end := 2 + int(raw[1])
	key := core.Key{Space: string(raw[2:end]), Bytes: raw[end:]}
	return key, key.Validate()
}

func entryValue(entry core.Entry) []byte {
	raw := make([]byte, 9, 9+len(entry.Value))
	binary.BigEndian.PutUint64(raw, entry.Tag)
	if entry.Present {
		raw[8] = 1
	}
	return append(raw, entry.Value...)
}

func decodeEntry(raw []byte) (core.Entry, error) {
	if len(raw) < 9 || raw[8] > 1 {
		return core.Entry{}, fmt.Errorf("%w: malformed entry", core.ErrInvalid)
	}
	e := core.Entry{Tag: binary.BigEndian.Uint64(raw), Present: raw[8] == 1, Value: raw[9:]}
	return e, e.Validate(false)
}
