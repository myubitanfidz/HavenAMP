package core

import (
	"bytes"
	"strings"
	"testing"
)

func TestRingBufferWriteWrapAndZeroValue(t *testing.T) {
	rb := NewRingBuffer(8)
	if _, err := rb.Write([]byte("abc")); err != nil {
		t.Fatalf("Write: %v", err)
	}
	if got := rb.String(); got != "abc" {
		t.Fatalf("String() = %q, want %q", got, "abc")
	}

	if _, err := rb.Write([]byte("defgh")); err != nil {
		t.Fatalf("Write exact cap: %v", err)
	}
	if got := rb.String(); got != "abcdefgh" {
		t.Fatalf("String() after exact cap = %q, want %q", got, "abcdefgh")
	}

	if _, err := rb.Write([]byte("123")); err != nil {
		t.Fatalf("Write wrap: %v", err)
	}
	if got := rb.String(); got != "defgh123" {
		t.Fatalf("String() after wrap = %q, want %q", got, "defgh123")
	}

	oversized := "PREFIX-01234567"
	if n, err := rb.Write([]byte(oversized)); err != nil || n != len(oversized) {
		t.Fatalf("Write oversized = (%d, %v), want (%d, nil)", n, err, len(oversized))
	}
	if got := rb.String(); got != "01234567" {
		t.Fatalf("String() after oversized = %q, want %q", got, "01234567")
	}

	rb.Reset()
	if got := rb.String(); got != "" || len(rb.Bytes()) != 0 {
		t.Fatalf("after Reset got %q / %d bytes", got, len(rb.Bytes()))
	}

	var zero RingBuffer
	_, _ = zero.Write(bytes.Repeat([]byte("A"), DefaultRingBufferBytes+5))
	_, _ = zero.Write([]byte("TAIL"))
	if got := zero.String(); len(got) != DefaultRingBufferBytes || !strings.HasSuffix(got, "TAIL") {
		t.Fatalf("zero-value RingBuffer len=%d suffixOK=%v", len(got), strings.HasSuffix(got, "TAIL"))
	}
}

func TestRingBufferTailSummary(t *testing.T) {
	rb := NewRingBuffer(128)
	_, _ = rb.Write([]byte("  line1 \r\n\r\nline2\r  \nline3\nline4  "))
	if got := rb.TailSummary(2); got != "line3\nline4" {
		t.Fatalf("TailSummary(2) = %q, want %q", got, "line3\nline4")
	}
	if got := rb.TailSummary(0); got != "line1\nline2\nline3\nline4" {
		t.Fatalf("TailSummary(0) = %q", got)
	}
}
