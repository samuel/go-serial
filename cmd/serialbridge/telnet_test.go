package main

import (
	"fmt"
	"reflect"
	"testing"
)

// recorder is a telnetHandler that records what it gets.
type recorder []string

func (r *recorder) data(p []byte)           { *r = append(*r, fmt.Sprintf("data %q", p)) }
func (r *recorder) negotiate(cmd, opt byte) { *r = append(*r, fmt.Sprintf("neg %d %d", cmd, opt)) }
func (r *recorder) subnegotiation(p []byte) { *r = append(*r, fmt.Sprintf("sb %v", p)) }
func (r *recorder) command(cmd byte)        { *r = append(*r, fmt.Sprintf("cmd %d", cmd)) }

func TestTelnetParser(t *testing.T) {
	tests := []struct {
		name string
		in   []string
		want []string
	}{
		{"data", []string{"ab", "c"}, []string{`data "ab"`, `data "c"`}},
		{"escaped IAC", []string{"a\xff\xffb"}, []string{`data "a\xffb"`}},
		{"IAC split", []string{"a\xff", "\xffb"}, []string{`data "a"`, `data "\xffb"`}},
		{"negotiation", []string{"x\xff\xfb\x2cy"}, []string{`data "x"`, "neg 251 44", `data "y"`}},
		{"negotiation split", []string{"\xff", "\xfd", "\x00"}, []string{"neg 253 0"}},
		{"subnegotiation", []string{"\xff\xfa\x2c\x01\x00\x00\xff\xff\xff\xf0z"}, []string{"sb [44 1 0 0 255]", `data "z"`}},
		{"subnegotiation split", []string{"\xff\xfa\x2c", "\x05\x08\xff", "\xf0"}, []string{"sb [44 5 8]"}},
		{"break and nop", []string{"\xff\xf3\xff\xf1"}, []string{"cmd 243", "cmd 241"}},
		{"bad subnegotiation", []string{"\xff\xfa\x2c\x01\xff\x01a"}, []string{`data "a"`}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var p telnetParser
			var r recorder
			for _, in := range tt.in {
				p.feed([]byte(in), &r)
			}
			if !reflect.DeepEqual([]string(r), tt.want) {
				t.Errorf("got  %q\nwant %q", r, tt.want)
			}
		})
	}
}

func TestTelnetSubnegOverflow(t *testing.T) {
	var p telnetParser
	var r recorder
	in := append([]byte{tnIAC, tnSB}, make([]byte, maxSubneg+1)...)
	in = append(in, tnIAC, tnSE, 'x', tnIAC, tnSB, 1, tnIAC, tnSE)
	p.feed(in, &r)
	if want := []string{`data "x"`, "sb [1]"}; !reflect.DeepEqual([]string(r), want) {
		t.Errorf("got %q", r)
	}
}

func TestEscapeIAC(t *testing.T) {
	if got := escapeIAC([]byte{1}, []byte{0xff, 2, 0xff}); !reflect.DeepEqual(got, []byte{1, 0xff, 0xff, 2, 0xff, 0xff}) {
		t.Errorf("escapeIAC = %v", got)
	}
}

func TestNegotiator(t *testing.T) {
	n := negotiator{supportUs: func(opt byte) bool { return opt == optBinary }}
	n.supportHim = n.supportUs
	steps := []struct {
		cmd, opt byte
		want     []byte
	}{
		{tnDO, optEcho, []byte{tnIAC, tnWONT, optEcho}},     // refused
		{tnDO, optBinary, []byte{tnIAC, tnWILL, optBinary}}, // accepted
		{tnDO, optBinary, nil},                              // already on
		{tnWILL, optBinary, []byte{tnIAC, tnDO, optBinary}},
		{tnWILL, optSGA, []byte{tnIAC, tnDONT, optSGA}},
		{tnWONT, optSGA, nil}, // already off
		{tnDONT, optBinary, []byte{tnIAC, tnWONT, optBinary}},
		{tnWONT, optBinary, []byte{tnIAC, tnDONT, optBinary}},
	}
	for i, s := range steps {
		if got := n.receive(s.cmd, s.opt); !reflect.DeepEqual(got, s.want) {
			t.Errorf("step %d: receive(%d, %d) = %v, want %v", i, s.cmd, s.opt, got, s.want)
		}
	}

	// Our own requests: the answer is not answered, and a request isn't repeated.
	if got := n.request(tnWILL, optBinary); !reflect.DeepEqual(got, []byte{tnIAC, tnWILL, optBinary}) {
		t.Errorf("request = %v", got)
	}
	if got := n.request(tnWILL, optBinary); got != nil {
		t.Errorf("repeated request = %v", got)
	}
	if got := n.receive(tnDO, optBinary); got != nil || !n.us[optBinary].on {
		t.Errorf("answer to request: %v, on %v", got, n.us[optBinary].on)
	}
	if got := n.request(tnDO, optComPort); got == nil {
		t.Error("no request")
	}
	if got := n.receive(tnWONT, optComPort); got != nil || n.him[optComPort].on {
		t.Errorf("refusal of request: %v, on %v", got, n.him[optComPort].on)
	}
}
