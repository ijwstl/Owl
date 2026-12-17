package terminal

import (
	"unicode/utf8"

	"golang.org/x/text/encoding/simplifiedchinese"
)

// StreamDecoder converts raw terminal byte streams into valid UTF-8 strings.
// It handles two real-world CJK edge cases transparently:
//  1. Multi-byte UTF-8 characters (e.g., 3-byte Chinese runes) split across consecutive Read() calls.
//  2. Legacy Windows CP936/GBK/GB18030 output emitted by native commands (ping, ipconfig, dir, etc.)
//     even inside a UTF-8 terminal session — automatically transcoded into clean UTF-8.
type StreamDecoder struct {
	pending []byte
}

// Decode decodes the next chunk of bytes from a terminal stream into clean UTF-8.
func (d *StreamDecoder) Decode(chunk []byte) string {
	if len(chunk) == 0 {
		return ""
	}
	data := chunk
	if len(d.pending) > 0 {
		data = make([]byte, len(d.pending)+len(chunk))
		copy(data, d.pending)
		copy(data[len(d.pending):], chunk)
		d.pending = nil
	}

	// Fast path: already completely valid UTF-8.
	if utf8.Valid(data) {
		return string(data)
	}

	// Check whether only the final 1..3 bytes are an incomplete UTF-8 sequence split at chunk boundary.
	maxTrim := 3
	if len(data) < maxTrim {
		maxTrim = len(data)
	}
	for trim := 1; trim <= maxTrim; trim++ {
		prefix := data[:len(data)-trim]
		tail := data[len(data)-trim:]
		if utf8.Valid(prefix) && isIncompleteUTF8Prefix(tail) {
			d.pending = append(d.pending[:0], tail...)
			return string(prefix)
		}
	}

	// Fallback for legacy Windows GBK / GB18030 Chinese byte streams.
	if decoded, err := simplifiedchinese.GB18030.NewDecoder().Bytes(data); err == nil && utf8.Valid(decoded) {
		return string(decoded)
	}

	// Last-resort UTF-8 sanitization so UI never receives invalid code units.
	return string(bytesToValidUTF8(data))
}

// Flush emits any remaining buffered bytes at EOF.
func (d *StreamDecoder) Flush() string {
	if len(d.pending) == 0 {
		return ""
	}
	raw := d.pending
	d.pending = nil
	if utf8.Valid(raw) {
		return string(raw)
	}
	if decoded, err := simplifiedchinese.GB18030.NewDecoder().Bytes(raw); err == nil && utf8.Valid(decoded) {
		return string(decoded)
	}
	return string(bytesToValidUTF8(raw))
}

func isIncompleteUTF8Prefix(tail []byte) bool {
	if len(tail) == 0 || len(tail) > 3 {
		return false
	}
	b0 := tail[0]
	var expected int
	switch {
	case b0&0xE0 == 0xC0:
		expected = 2
	case b0&0xF0 == 0xE0:
		expected = 3
	case b0&0xF8 == 0xF0:
		expected = 4
	default:
		return false
	}
	if len(tail) >= expected {
		return false
	}
	for i := 1; i < len(tail); i++ {
		if tail[i]&0xC0 != 0x80 {
			return false
		}
	}
	return true
}

func bytesToValidUTF8(data []byte) []byte {
	out := make([]byte, 0, len(data))
	for len(data) > 0 {
		r, size := utf8.DecodeRune(data)
		out = utf8.AppendRune(out, r)
		data = data[size:]
	}
	return out
}
