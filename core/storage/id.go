package storage

import (
	"crypto/rand"
	"encoding/binary"
	"fmt"
	"time"
)

// NewID generates a time-sortable RFC 9562 UUIDv7 identifier without external dependencies.
func NewID() string {
	var b [16]byte
	ms := uint64(time.Now().UnixMilli())

	// 48-bit big-endian Unix timestamp in milliseconds.
	b[0] = byte(ms >> 40)
	b[1] = byte(ms >> 32)
	b[2] = byte(ms >> 24)
	b[3] = byte(ms >> 16)
	b[4] = byte(ms >> 8)
	b[5] = byte(ms)

	// 80 bits of cryptographic randomness.
	if _, err := rand.Read(b[6:]); err != nil {
		// Fallback to monotonic time bits if crypto/rand ever fails unexpectedly.
		binary.BigEndian.PutUint64(b[6:14], uint64(time.Now().UnixNano()))
	}

	// Set version 7 (0111) and RFC 4122/9562 variant (10).
	b[6] = (b[6] & 0x0f) | 0x70
	b[8] = (b[8] & 0x3f) | 0x80

	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
