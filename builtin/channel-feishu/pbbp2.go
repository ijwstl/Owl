package channelfeishu

import (
	"fmt"
	"strconv"
	"sync"
	"time"

	"google.golang.org/protobuf/encoding/protowire"
)

const (
	frameMethodControl int32 = 0
	frameMethodData    int32 = 1

	frameTypePing  = "ping"
	frameTypePong  = "pong"
	frameTypeEvent = "event"
	frameTypeCard  = "card"
)

// wsHeader maps to Feishu pbbp2.Header (field 1: key, field 2: value).
type wsHeader struct {
	Key   string
	Value string
}

// wsFrame maps to Feishu Open Platform pbbp2.Frame binary WebSocket protobuf envelope.
type wsFrame struct {
	SeqID           uint64
	LogID           uint64
	Service         int32
	Method          int32
	Headers         []wsHeader
	PayloadEncoding string
	PayloadType     string
	Payload         []byte
	LogIDNew        string
}

func (f *wsFrame) getHeader(key string) string {
	for _, h := range f.Headers {
		if h.Key == key {
			return h.Value
		}
	}
	return ""
}

func (f *wsFrame) setHeader(key, val string) {
	for i := range f.Headers {
		if f.Headers[i].Key == key {
			f.Headers[i].Value = val
			return
		}
	}
	f.Headers = append(f.Headers, wsHeader{Key: key, Value: val})
}

func encodeWSFrame(f *wsFrame) []byte {
	var b []byte
	if f.SeqID != 0 {
		b = protowire.AppendTag(b, 1, protowire.VarintType)
		b = protowire.AppendVarint(b, f.SeqID)
	}
	if f.LogID != 0 {
		b = protowire.AppendTag(b, 2, protowire.VarintType)
		b = protowire.AppendVarint(b, f.LogID)
	}
	if f.Service != 0 {
		b = protowire.AppendTag(b, 3, protowire.VarintType)
		b = protowire.AppendVarint(b, uint64(f.Service))
	}
	if f.Method != 0 {
		b = protowire.AppendTag(b, 4, protowire.VarintType)
		b = protowire.AppendVarint(b, uint64(f.Method))
	}
	for _, h := range f.Headers {
		hb := encodeWSHeader(h)
		b = protowire.AppendTag(b, 5, protowire.BytesType)
		b = protowire.AppendBytes(b, hb)
	}
	if f.PayloadEncoding != "" {
		b = protowire.AppendTag(b, 6, protowire.BytesType)
		b = protowire.AppendString(b, f.PayloadEncoding)
	}
	if f.PayloadType != "" {
		b = protowire.AppendTag(b, 7, protowire.BytesType)
		b = protowire.AppendString(b, f.PayloadType)
	}
	if len(f.Payload) > 0 {
		b = protowire.AppendTag(b, 8, protowire.BytesType)
		b = protowire.AppendBytes(b, f.Payload)
	}
	if f.LogIDNew != "" {
		b = protowire.AppendTag(b, 9, protowire.BytesType)
		b = protowire.AppendString(b, f.LogIDNew)
	}
	return b
}

func encodeWSHeader(h wsHeader) []byte {
	var b []byte
	if h.Key != "" {
		b = protowire.AppendTag(b, 1, protowire.BytesType)
		b = protowire.AppendString(b, h.Key)
	}
	if h.Value != "" {
		b = protowire.AppendTag(b, 2, protowire.BytesType)
		b = protowire.AppendString(b, h.Value)
	}
	return b
}

func decodeWSFrame(data []byte) (*wsFrame, error) {
	f := &wsFrame{}
	b := data
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return nil, fmt.Errorf("feishu pbbp2: invalid tag: %w", protowire.ParseError(n))
		}
		b = b[n:]
		switch num {
		case 1:
			if typ != protowire.VarintType {
				n = protowire.ConsumeFieldValue(num, typ, b)
				if n < 0 {
					return nil, protowire.ParseError(n)
				}
				b = b[n:]
				continue
			}
			v, m := protowire.ConsumeVarint(b)
			if m < 0 {
				return nil, protowire.ParseError(m)
			}
			f.SeqID = v
			b = b[m:]
		case 2:
			v, m := protowire.ConsumeVarint(b)
			if m < 0 {
				return nil, protowire.ParseError(m)
			}
			f.LogID = v
			b = b[m:]
		case 3:
			v, m := protowire.ConsumeVarint(b)
			if m < 0 {
				return nil, protowire.ParseError(m)
			}
			f.Service = int32(v)
			b = b[m:]
		case 4:
			v, m := protowire.ConsumeVarint(b)
			if m < 0 {
				return nil, protowire.ParseError(m)
			}
			f.Method = int32(v)
			b = b[m:]
		case 5:
			raw, m := protowire.ConsumeBytes(b)
			if m < 0 {
				return nil, protowire.ParseError(m)
			}
			h, err := decodeWSHeader(raw)
			if err != nil {
				return nil, err
			}
			f.Headers = append(f.Headers, h)
			b = b[m:]
		case 6:
			s, m := protowire.ConsumeString(b)
			if m < 0 {
				return nil, protowire.ParseError(m)
			}
			f.PayloadEncoding = s
			b = b[m:]
		case 7:
			s, m := protowire.ConsumeString(b)
			if m < 0 {
				return nil, protowire.ParseError(m)
			}
			f.PayloadType = s
			b = b[m:]
		case 8:
			p, m := protowire.ConsumeBytes(b)
			if m < 0 {
				return nil, protowire.ParseError(m)
			}
			cp := make([]byte, len(p))
			copy(cp, p)
			f.Payload = cp
			b = b[m:]
		case 9:
			s, m := protowire.ConsumeString(b)
			if m < 0 {
				return nil, protowire.ParseError(m)
			}
			f.LogIDNew = s
			b = b[m:]
		default:
			m := protowire.ConsumeFieldValue(num, typ, b)
			if m < 0 {
				return nil, protowire.ParseError(m)
			}
			b = b[m:]
		}
	}
	return f, nil
}

func decodeWSHeader(data []byte) (wsHeader, error) {
	var h wsHeader
	b := data
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return wsHeader{}, protowire.ParseError(n)
		}
		b = b[n:]
		switch num {
		case 1:
			s, m := protowire.ConsumeString(b)
			if m < 0 {
				return wsHeader{}, protowire.ParseError(m)
			}
			h.Key = s
			b = b[m:]
		case 2:
			s, m := protowire.ConsumeString(b)
			if m < 0 {
				return wsHeader{}, protowire.ParseError(m)
			}
			h.Value = s
			b = b[m:]
		default:
			m := protowire.ConsumeFieldValue(num, typ, b)
			if m < 0 {
				return wsHeader{}, protowire.ParseError(m)
			}
			b = b[m:]
		}
	}
	return h, nil
}

// frameCombiner reassembles multi-part Feishu pbbp2 data frames (sum > 1).
type frameCombiner struct {
	mu    sync.Mutex
	parts map[string]*pendingFrameParts
}

type pendingFrameParts struct {
	chunks    [][]byte
	received  int
	createdAt time.Time
}

func newFrameCombiner() *frameCombiner {
	return &frameCombiner{
		parts: make(map[string]*pendingFrameParts),
	}
}

func (c *frameCombiner) Combine(f *wsFrame) ([]byte, bool) {
	sum, _ := strconv.Atoi(f.getHeader("sum"))
	seq, _ := strconv.Atoi(f.getHeader("seq"))
	msgID := f.getHeader("message_id")
	if sum <= 1 || msgID == "" {
		return f.Payload, true
	}
	if seq < 0 || seq >= sum || sum > 64 {
		return f.Payload, true
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	now := time.Now()
	if len(c.parts) > 128 {
		for k, v := range c.parts {
			if now.Sub(v.createdAt) > 30*time.Second {
				delete(c.parts, k)
			}
		}
	}

	entry, ok := c.parts[msgID]
	if !ok || len(entry.chunks) != sum {
		entry = &pendingFrameParts{
			chunks:    make([][]byte, sum),
			createdAt: now,
		}
		c.parts[msgID] = entry
	}
	if entry.chunks[seq] == nil {
		entry.received++
	}
	entry.chunks[seq] = f.Payload

	if entry.received < sum {
		return nil, false
	}
	delete(c.parts, msgID)

	total := 0
	for _, ch := range entry.chunks {
		total += len(ch)
	}
	merged := make([]byte, 0, total)
	for _, ch := range entry.chunks {
		merged = append(merged, ch...)
	}
	return merged, true
}
