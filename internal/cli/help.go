package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"reflect"
	"strconv"
	"strings"
	"unicode"
)

// Help is a command's -h text.
type Help struct {
	Name     string
	Summary  string   // what the command does
	Usage    []string // usage lines, without the name
	Details  string   // paragraphs after the usage
	Examples []Example
	Groups   []FlagGroup // every flag belongs to exactly one group
}

// Example is a command line and what it does.
type Example struct {
	Command string
	Note    string
}

// FlagGroup is a titled list of flags, in the order shown.
type FlagGroup struct {
	Title string
	Flags []string
}

// ModeFlagNames are the flags ModeFlags registers.
var ModeFlagNames = []string{"baud", "data", "parity", "stop", "flow"}

// LineFlagNames are the flags LineFlags registers.
var LineFlagNames = []string{"dtr", "rts"}

const (
	helpWidth     = 80
	flagColumnMax = 24
)

// Check reports a flag that isn't in a group, or a group entry that isn't a flag.
func (h *Help) Check(fs *flag.FlagSet) error {
	grouped := make(map[string]bool)
	var errs []error
	for _, g := range h.Groups {
		for _, name := range g.Flags {
			if fs.Lookup(name) == nil {
				errs = append(errs, fmt.Errorf("group %q: no flag -%s", g.Title, name))
			}
			if grouped[name] {
				errs = append(errs, fmt.Errorf("flag -%s is in two groups", name))
			}
			grouped[name] = true
		}
	}
	fs.VisitAll(func(f *flag.Flag) {
		if !grouped[f.Name] {
			errs = append(errs, fmt.Errorf("flag -%s is in no group", f.Name))
		}
	})
	return errors.Join(errs...)
}

// Parse parses args into fs. For -h it prints the help to out and returns flag.ErrHelp; other
// parse errors are returned as a UsageError.
func (h *Help) Parse(fs *flag.FlagSet, args []string, out io.Writer) error {
	fs.SetOutput(io.Discard)
	fs.Usage = func() {}
	err := fs.Parse(args)
	switch {
	case errors.Is(err, flag.ErrHelp):
		h.Print(out, fs)
		return err
	case err != nil:
		return UsageError(err.Error())
	}
	return nil
}

// Print writes the help to w. It panics if the groups don't match fs (see Check).
func (h *Help) Print(w io.Writer, fs *flag.FlagSet) {
	if err := h.Check(fs); err != nil {
		panic(err)
	}
	var b strings.Builder
	b.WriteString(wrap(h.Summary, "", helpWidth))
	b.WriteString("\nusage:\n")
	for _, u := range h.Usage {
		fmt.Fprintf(&b, "  %s %s\n", h.Name, u)
	}
	for p := range strings.SplitSeq(strings.TrimSpace(h.Details), "\n\n") {
		if p != "" {
			b.WriteString("\n" + wrap(p, "", helpWidth))
		}
	}
	if len(h.Examples) > 0 {
		b.WriteString("\nexamples:\n")
		for _, e := range h.Examples {
			fmt.Fprintf(&b, "  %s\n", e.Command)
			if e.Note != "" {
				b.WriteString(wrap(e.Note, "      ", helpWidth))
			}
		}
	}

	type line struct{ name, usage string }
	groups := make([][]line, len(h.Groups))
	var col int
	for i, g := range h.Groups {
		for _, name := range g.Flags {
			f := fs.Lookup(name)
			arg, usage := flag.UnquoteUsage(f)
			l := line{name: "-" + name, usage: usage + defaultText(f)}
			if arg != "" {
				l.name += " " + arg
			}
			groups[i] = append(groups[i], l)
			if n := len(l.name); n <= flagColumnMax {
				col = max(col, n)
			}
		}
	}
	col += 4 // two spaces before the name, two after
	indent := strings.Repeat(" ", col)
	for i, g := range h.Groups {
		fmt.Fprintf(&b, "\n%s:\n", g.Title)
		for _, l := range groups[i] {
			lead := "  " + l.name
			if len(lead)+2 > col {
				b.WriteString(lead + "\n" + wrap(l.usage, indent, helpWidth))
				continue
			}
			text := wrap(l.usage, indent, helpWidth)
			b.WriteString(lead + text[len(lead):])
		}
	}
	io.WriteString(w, b.String()) //nolint:errcheck // help text
}

// defaultText is " (default v)" for a flag whose default isn't its type's zero value.
func defaultText(f *flag.Flag) string {
	if f.DefValue == "" {
		return ""
	}
	g, ok := f.Value.(flag.Getter)
	if !ok {
		return fmt.Sprintf(" (default %s)", f.DefValue)
	}
	v := g.Get()
	if v == nil || reflect.ValueOf(v).IsZero() {
		return ""
	}
	if s, ok := v.(string); ok && strings.ContainsFunc(s, special) {
		return fmt.Sprintf(" (default %s)", strconv.Quote(s))
	}
	return fmt.Sprintf(" (default %s)", f.DefValue)
}

// special reports whether a default containing r needs quotes to read clearly.
func special(r rune) bool {
	return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune(".:/_-", r)
}

// wrap fills text into lines of at most width columns, each starting with indent.
func wrap(text, indent string, width int) string {
	var b strings.Builder
	n := 0
	for word := range strings.FieldsSeq(text) {
		switch {
		case n == 0:
			b.WriteString(indent)
			n = len(indent)
		case n+1+len(word) > width:
			b.WriteString("\n" + indent)
			n = len(indent)
		default:
			b.WriteByte(' ')
			n++
		}
		b.WriteString(word)
		n += len(word)
	}
	b.WriteByte('\n')
	return b.String()
}

// UsageError is a mistake in the command line.
type UsageError string

func (e UsageError) Error() string { return string(e) }

// ErrUsageShown means the command printed its help as an error, such as when run without
// arguments; Main exits without another message.
var ErrUsageShown = errors.New("usage shown")

// Main runs a command and exits: with status 0 on success or -h, 2 on a usage error (with a
// pointer to -h), and 1 on any other error.
func Main(name string, run func() error) {
	err := run()
	switch {
	case err == nil, errors.Is(err, flag.ErrHelp):
		return
	case errors.Is(err, ErrUsageShown):
		os.Exit(2)
	}
	fmt.Fprintf(os.Stderr, "%s: %v\n", name, err) //nolint:errcheck // nothing to do if stderr fails
	if _, ok := errors.AsType[UsageError](err); ok {
		fmt.Fprintf(os.Stderr, "run '%s -h' for help\n", name) //nolint:errcheck // as above
		os.Exit(2)
	}
	os.Exit(1)
}

// OptionalBool is a boolean flag that records whether it was given. Its default prints as
// nothing, since an unset flag leaves the setting to something else.
type OptionalBool struct {
	set, value bool
}

// Set implements flag.Value.
func (b *OptionalBool) Set(s string) error {
	v, err := strconv.ParseBool(s)
	if err != nil {
		return err
	}
	b.set, b.value = true, v
	return nil
}

func (b *OptionalBool) String() string {
	if b == nil || !b.set {
		return ""
	}
	return strconv.FormatBool(b.value)
}

// Get implements flag.Getter: nil if unset.
func (b *OptionalBool) Get() any { return b.Ptr() }

// IsBoolFlag lets the flag be given without a value.
func (b *OptionalBool) IsBoolFlag() bool { return true }

// Ptr returns the value, or nil if the flag wasn't given.
func (b *OptionalBool) Ptr() *bool {
	if !b.set {
		return nil
	}
	v := b.value
	return &v
}

// LineFlags holds -dtr and -rts.
type LineFlags struct {
	DTR, RTS OptionalBool
}

// Register adds -dtr and -rts to fs.
func (f *LineFlags) Register(fs *flag.FlagSet) {
	fs.Var(&f.DTR, "dtr", "set DTR on open (-dtr=false clears it; default: the driver's setting, usually on)")
	fs.Var(&f.RTS, "rts", "set RTS on open (-rts=false clears it; default: the driver's setting, usually on)")
}

// Given reports whether -dtr or -rts was given.
func (f *LineFlags) Given() bool { return f.DTR.set || f.RTS.set }
