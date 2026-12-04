package main

import (
	"reflect"
	"testing"
)

func TestKeyHandler(t *testing.T) {
	const esc = 0x1d
	tests := []struct {
		name string
		in   []string
		want []event
	}{
		{"text", []string{"ab\rc"}, []event{{send: []byte("ab\r\nc"), echo: []byte("ab\nc")}}},
		{"quit", []string{"x\x1dq"}, []event{{send: []byte("x"), echo: []byte("x")}, {cmd: cmdQuit}}},
		{"escape split", []string{"\x1d", "d"}, []event{{cmd: cmdDTR}}},
		{"escape twice", []string{"\x1d\x1dz"}, []event{{send: []byte("\x1dz"), echo: []byte("\x1dz")}}},
		{"unknown", []string{"\x1d!"}, []event{{cmd: cmdHelp}}},
		{"baud", []string{"\x1db96", "01\x7f0\r"}, []event{
			{show: "baud rate: "}, {show: "9"}, {show: "6"}, {show: "0"}, {show: "1"}, {show: "\b \b"}, {show: "0"},
			{show: "\n"}, {cmd: cmdBaud, baud: 9600},
		}},
		{"baud canceled", []string{"\x1db1\x1bz"}, []event{
			{show: "baud rate: "}, {show: "1"}, {show: " canceled\n"}, {send: []byte("z"), echo: []byte("z")},
		}},
		{"baud empty", []string{"\x1db\r"}, []event{{show: "baud rate: "}, {show: "\n"}}},
		{"baud ignores letters", []string{"\x1dbx\x7f\r"}, []event{{show: "baud rate: "}, {show: "\n"}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			k := keyHandler{esc: esc, enter: '\r', nl: omapCRLF.bytes()}
			var got []event
			for _, in := range tt.in {
				got = append(got, k.feed([]byte(in))...)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got  %+v\nwant %+v", got, tt.want)
			}
		})
	}
}

func TestNoEscape(t *testing.T) {
	k := keyHandler{enter: '\n', nl: omapCR.bytes()}
	got := k.feed([]byte("\x00a\n"))
	want := []event{{send: []byte("\x00a\r"), echo: []byte("\x00a\n")}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v", got)
	}
}

func TestParseEscape(t *testing.T) {
	for in, want := range map[string]byte{"": 0, "]": 0x1d, "a": 0x01, "A": 0x01, "^": 0x1e} {
		got, err := parseEscape(in)
		if err != nil || got != want {
			t.Errorf("parseEscape(%q) = %#x, %v", in, got, err)
		}
	}
	for _, in := range []string{"1", "ab", "~", "@"} {
		if _, err := parseEscape(in); err == nil {
			t.Errorf("parseEscape(%q): no error", in)
		}
	}
	if got := keyName(0x1d); got != "Ctrl-]" {
		t.Errorf("keyName = %q", got)
	}
}
