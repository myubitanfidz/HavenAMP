package core

import (
	"strings"
	"sync"
)

// DefaultRingBufferBytes is the capacity used when a RingBuffer is zero-valued or constructed with <= 0.
const DefaultRingBufferBytes = 4096

// RingBuffer is a mutex-protected circular byte buffer that retains the most recent capacity bytes.
type RingBuffer struct {
	mu   sync.Mutex
	buf  []byte
	cap  int
	pos  int
	full bool
}

// NewRingBuffer creates a RingBuffer with maxBytes capacity (defaulting to DefaultRingBufferBytes if <= 0).
func NewRingBuffer(maxBytes int) *RingBuffer {
	if maxBytes <= 0 {
		maxBytes = DefaultRingBufferBytes
	}
	return &RingBuffer{
		buf: make([]byte, maxBytes),
		cap: maxBytes,
	}
}

func (b *RingBuffer) ensureInitLocked() {
	if b.cap <= 0 || len(b.buf) == 0 {
		b.cap = DefaultRingBufferBytes
		b.buf = make([]byte, b.cap)
		b.pos = 0
		b.full = false
	}
}

// Write appends p to the ring buffer, overwriting the oldest retained bytes once capacity is exceeded.
func (b *RingBuffer) Write(p []byte) (int, error) {
	n := len(p)
	if n == 0 {
		return 0, nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.ensureInitLocked()

	if n >= b.cap {
		copy(b.buf, p[n-b.cap:])
		b.pos = 0
		b.full = true
		return n, nil
	}

	rem := b.cap - b.pos
	if n <= rem {
		copy(b.buf[b.pos:], p)
		b.pos += n
		if b.pos == b.cap {
			b.pos = 0
			b.full = true
		}
		return n, nil
	}

	copy(b.buf[b.pos:], p[:rem])
	copy(b.buf, p[rem:])
	b.pos = n - rem
	b.full = true
	return n, nil
}

// Bytes returns a chronological copy of the currently retained bytes.
func (b *RingBuffer) Bytes() []byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.cap <= 0 || len(b.buf) == 0 {
		return nil
	}
	if !b.full {
		if b.pos == 0 {
			return nil
		}
		out := make([]byte, b.pos)
		copy(out, b.buf[:b.pos])
		return out
	}
	out := make([]byte, b.cap)
	first := copy(out, b.buf[b.pos:])
	copy(out[first:], b.buf[:b.pos])
	return out
}

// String returns the chronological retained bytes without trimming whitespace.
func (b *RingBuffer) String() string {
	return string(b.Bytes())
}

// TailSummary normalizes line endings, trims each line, drops empty lines, and returns up to maxLines trailing lines.
func (b *RingBuffer) TailSummary(maxLines int) string {
	raw := b.String()
	if raw == "" {
		return ""
	}
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	raw = strings.ReplaceAll(raw, "\r", "\n")
	lines := strings.Split(raw, "\n")
	filtered := make([]string, 0, len(lines))
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed != "" {
			filtered = append(filtered, trimmed)
		}
	}
	if len(filtered) == 0 {
		return ""
	}
	if maxLines > 0 && len(filtered) > maxLines {
		filtered = filtered[len(filtered)-maxLines:]
	}
	return strings.Join(filtered, "\n")
}

// Reset clears the retained buffer contents without releasing the backing slice.
func (b *RingBuffer) Reset() {
	b.mu.Lock()
	b.pos = 0
	b.full = false
	b.mu.Unlock()
}
