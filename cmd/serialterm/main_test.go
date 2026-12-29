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
	var out bytes.Buffer
	if err := runMain([]string{"-h"}, &out); !errors.Is(err, flag.ErrHelp) || !strings.Contains(out.String(), "examples:") {
		t.Errorf("-h: %v\n%s", err, out.String())
	}
	for _, args := range [][]string{{"-bad"}, {"a", "b"}} {
		if _, ok := errors.AsType[cli.UsageError](runMain(args, &out)); !ok {
			t.Errorf("%v: not a usage error", args)
		}
	}
}
