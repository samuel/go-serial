package main

import (
	"bytes"
	"errors"
	"flag"
	"strings"
	"testing"

	"samuelks.com/serial/internal/cli"
)

func TestArgs(t *testing.T) {
	var out, errOut bytes.Buffer
	if err := runMain([]string{"-h"}, &out, &errOut); !errors.Is(err, flag.ErrHelp) || !strings.Contains(out.String(), "examples:") {
		t.Errorf("-h: %v\n%s", err, out.String())
	}
	out.Reset()
	if err := runMain(nil, &out, &errOut); !errors.Is(err, cli.ErrUsageShown) || !strings.Contains(errOut.String(), "usage:") {
		t.Errorf("no args: %v\n%s", err, errOut.String())
	}
	for _, args := range [][]string{
		{"-bad"},
		{"-protocol", "x", "p"},
		{"-second", "x", "p"},
		{"a", "b"},
		{"-pty", "link", "p"},
		{"-max", "2", "p"},
		{"-connect", "h:1", "-listen", ":1", "p"},
		{"-protocol", "rfc2217", "-second", "share", "p"},
	} {
		if _, ok := errors.AsType[cli.UsageError](runMain(args, &out, &errOut)); !ok {
			t.Errorf("%v: not a usage error", args)
		}
	}
}
