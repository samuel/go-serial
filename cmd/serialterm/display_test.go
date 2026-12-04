package main

import (
	"bytes"
	"testing"
	"time"
)

func TestTextFilter(t *testing.T) {
	tests := []struct {
		mode inMap
		in   []string
		want string
	}{
		{imapLF, []string{"a\r\nb\n"}, "a\r\nb\n"},
		{imapCR, []string{"a\rb\r\nc\n"}, "a\nb\nc\n"},
		{imapCR, []string{"a\r", "\nb"}, "a\nb"}, // CRLF split across reads
		{imapCR, []string{"\r\r\n\n"}, "\n\n\n"},
		{imapRaw, []string{"a\rb\n"}, "a\rb\n"},
	}
	for _, tt := range tests {
		f := textFilter{mode: tt.mode}
		var got []byte
		for _, in := range tt.in {
			got = f.apply(got, []byte(in))
		}
		if string(got) != tt.want {
			t.Errorf("%d %q: got %q, want %q", tt.mode, tt.in, got, tt.want)
		}
	}
}

func TestHexDumper(t *testing.T) {
	var h hexDumper
	got := h.apply(nil, []byte("Hello, "))
	got = h.apply(got, []byte("world!\n\x00\xffabcdefgh"))
	got = h.flush(got)
	want := "00000000  48 65 6c 6c 6f 2c 20 77  6f 72 6c 64 21 0a 00 ff  |Hello, world!...|\n" +
		"00000010  61 62 63 64 65 66 67 68                           |abcdefgh|\n"
	if string(got) != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
	if got := h.flush(nil); got != nil {
		t.Errorf("second flush = %q", got)
	}
}

func TestTermWriter(t *testing.T) {
	var b bytes.Buffer
	w := termWriter{w: &b, crlf: true}
	if !w.atLineStart() {
		t.Error("new writer not at line start")
	}
	if err := w.writeText([]byte("a\nb")); err != nil {
		t.Fatal(err)
	}
	if w.atLineStart() {
		t.Error("at line start after b")
	}
	if err := w.writeRaw([]byte("\n")); err != nil {
		t.Fatal(err)
	}
	if !w.atLineStart() || b.String() != "a\r\nb\n" {
		t.Errorf("wrote %q", b.String())
	}
}

func TestStampWriter(t *testing.T) {
	var b bytes.Buffer
	now := time.Date(2026, 12, 4, 10, 0, 0, 123456000, time.UTC)
	w := stampWriter{w: &b, now: func() time.Time { return now }}
	for _, s := range []string{"ab", "c\nd\n", "", "\ne"} {
		if n, err := w.Write([]byte(s)); err != nil || n != len(s) {
			t.Fatalf("Write = %d, %v", n, err)
		}
	}
	ts := "2026-12-04T10:00:00.123456Z "
	if want := ts + "abc\n" + ts + "d\n" + ts + "\n" + ts + "e"; b.String() != want {
		t.Errorf("got %q, want %q", b.String(), want)
	}
}
