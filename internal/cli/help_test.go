package cli

import (
	"errors"
	"flag"
	"strings"
	"testing"
)

func testHelp() (*Help, *flag.FlagSet) {
	fs := flag.NewFlagSet("cmd", flag.ContinueOnError)
	fs.String("name", "a b", "the `name` to use")
	fs.String("dir", "/tmp", "the `dir`")
	fs.Int("count", 0, "how many")
	fs.Bool("v", false, "verbose")
	var lf LineFlags
	lf.Register(fs)
	h := &Help{
		Name:     "cmd",
		Summary:  "cmd does things.",
		Usage:    []string{"[flags] arg"},
		Details:  "First paragraph.\n\nSecond paragraph.",
		Examples: []Example{{Command: "cmd x", Note: "does x"}},
		Groups: []FlagGroup{
			{Title: "main", Flags: []string{"name", "dir", "count"}},
			{Title: "other", Flags: []string{"v", "dtr", "rts"}},
		},
	}
	return h, fs
}

func TestHelpPrint(t *testing.T) {
	h, fs := testHelp()
	var b strings.Builder
	h.Print(&b, fs)
	got := b.String()
	for _, want := range []string{
		"cmd does things.\n\nusage:\n  cmd [flags] arg\n\nFirst paragraph.\n\nSecond paragraph.\n",
		"examples:\n  cmd x\n      does x\n",
		"main:\n  -name name  the name to use (default \"a b\")\n",
		"  -dir dir    the dir (default /tmp)\n",
		"  -count int  how many\n",
		"other:\n  -v          verbose\n",
		"  -dtr        set DTR on open (-dtr=false clears it; default: the driver's\n              setting, usually on)\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("help lacks %q:\n%s", want, got)
		}
	}
	for line := range strings.Lines(got) {
		if len(line) > helpWidth+1 {
			t.Errorf("line too long: %q", line)
		}
	}
}

func TestHelpCheck(t *testing.T) {
	h, fs := testHelp()
	if err := h.Check(fs); err != nil {
		t.Fatal(err)
	}
	h.Groups[0].Flags = append(h.Groups[0].Flags, "missing", "v")
	h.Groups[1].Flags = []string{"v", "dtr"}
	err := h.Check(fs)
	for _, want := range []string{"no flag -missing", "-v is in two groups", "-rts is in no group"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("Check = %v, want %q", err, want)
		}
	}
}

func TestHelpParse(t *testing.T) {
	h, fs := testHelp()
	var b strings.Builder
	if err := h.Parse(fs, []string{"-h"}, &b); !errors.Is(err, flag.ErrHelp) || b.Len() == 0 {
		t.Errorf("-h: err %v, %d bytes of help", err, b.Len())
	}
	h, fs = testHelp()
	b.Reset()
	err := h.Parse(fs, []string{"-bad"}, &b)
	if _, ok := errors.AsType[UsageError](err); !ok || b.Len() != 0 {
		t.Errorf("-bad: err %v, output %q", err, b.String())
	}
}

func TestLineFlags(t *testing.T) {
	for _, tt := range []struct {
		args     []string
		dtr, rts *bool
	}{
		{nil, nil, nil},
		{[]string{"-dtr"}, new(true), nil},
		{[]string{"-dtr=false", "-rts"}, new(false), new(true)},
	} {
		fs := flag.NewFlagSet("cmd", flag.ContinueOnError)
		var lf LineFlags
		lf.Register(fs)
		if err := fs.Parse(tt.args); err != nil {
			t.Fatal(err)
		}
		same := func(a, b *bool) bool { return (a == nil) == (b == nil) && (a == nil || *a == *b) }
		if !same(lf.DTR.Ptr(), tt.dtr) || !same(lf.RTS.Ptr(), tt.rts) || lf.Given() != (len(tt.args) > 0) {
			t.Errorf("%v: dtr %v rts %v given %v", tt.args, lf.DTR.Ptr(), lf.RTS.Ptr(), lf.Given())
		}
	}
}
