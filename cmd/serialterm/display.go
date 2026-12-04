package main

import (
	"bytes"
	"fmt"
	"io"
	"time"
)

// inMap is how received line endings are shown.
type inMap int

const (
	imapLF  inMap = iota // LF ends a line; bytes are shown as received
	imapCR               // CR ends a line; an LF right after a CR is dropped
	imapRaw              // no translation, not even LF to CRLF on a raw terminal
)

func parseInMap(s string) (inMap, error) {
	switch s {
	case "lf":
		return imapLF, nil
	case "cr":
		return imapCR, nil
	case "raw":
		return imapRaw, nil
	}
	return 0, fmt.Errorf("unknown -imap %q", s)
}

// outMap is what the Enter key sends.
type outMap int

const (
	omapCR outMap = iota
	omapLF
	omapCRLF
)

func parseOutMap(s string) (outMap, error) {
	switch s {
	case "cr":
		return omapCR, nil
	case "lf":
		return omapLF, nil
	case "crlf":
		return omapCRLF, nil
	}
	return 0, fmt.Errorf("unknown -omap %q", s)
}

func (m outMap) bytes() []byte {
	switch m {
	case omapLF:
		return []byte{'\n'}
	case omapCRLF:
		return []byte{'\r', '\n'}
	}
	return []byte{'\r'}
}

// textFilter turns received bytes into text lines ending in LF.
type textFilter struct {
	mode   inMap
	prevCR bool
}

func (f *textFilter) apply(dst, p []byte) []byte {
	if f.mode != imapCR {
		return append(dst, p...)
	}
	for _, b := range p {
		switch {
		case b == '\r':
			dst = append(dst, '\n')
		case b == '\n' && f.prevCR:
		default:
			dst = append(dst, b)
		}
		f.prevCR = b == '\r'
	}
	return dst
}

// hexDumper formats received bytes like hexdump -C, one line per 16 bytes. A line is shown as
// its bytes arrive and gets its ASCII column when it is full.
type hexDumper struct {
	off  int64
	line [16]byte
	n    int
}

func (h *hexDumper) apply(dst, p []byte) []byte {
	for _, b := range p {
		if h.n == 0 {
			dst = fmt.Appendf(dst, "%08x  ", h.off)
		}
		dst = fmt.Appendf(dst, "%02x ", b)
		if h.n == 7 {
			dst = append(dst, ' ')
		}
		h.line[h.n] = b
		h.n++
		h.off++
		if h.n == len(h.line) {
			dst = h.ascii(dst)
		}
	}
	return dst
}

// flush finishes a partial line.
func (h *hexDumper) flush(dst []byte) []byte {
	if h.n == 0 {
		return dst
	}
	for i := h.n; i < len(h.line); i++ {
		dst = append(dst, "   "...)
		if i == 7 {
			dst = append(dst, ' ')
		}
	}
	return h.ascii(dst)
}

func (h *hexDumper) ascii(dst []byte) []byte {
	dst = append(dst, " |"...)
	for _, b := range h.line[:h.n] {
		if b < ' ' || b > '~' {
			b = '.'
		}
		dst = append(dst, b)
	}
	h.n = 0
	return append(dst, "|\n"...)
}

// termWriter writes to a terminal, turning LF into CRLF when the terminal is in raw mode.
type termWriter struct {
	w    io.Writer
	crlf bool
	mid  bool // the last byte written wasn't LF
}

// writeText writes text with LF line endings.
func (t *termWriter) writeText(p []byte) error {
	if !t.crlf {
		return t.writeRaw(p)
	}
	return t.writeRaw(bytes.ReplaceAll(p, []byte{'\n'}, []byte{'\r', '\n'}))
}

// writeRaw writes p without translation.
func (t *termWriter) writeRaw(p []byte) error {
	if len(p) == 0 {
		return nil
	}
	t.mid = p[len(p)-1] != '\n'
	_, err := t.w.Write(p)
	return err
}

func (t *termWriter) atLineStart() bool { return !t.mid }

// stampWriter writes a timestamp at the start of each line.
type stampWriter struct {
	w   io.Writer
	now func() time.Time
	mid bool
}

const stampFormat = "2006-01-02T15:04:05.000000Z07:00 "

func (s *stampWriter) Write(p []byte) (int, error) {
	var b []byte
	for rest := p; len(rest) > 0; {
		if !s.mid {
			b = s.now().AppendFormat(b, stampFormat)
			s.mid = true
		}
		i := bytes.IndexByte(rest, '\n')
		if i < 0 {
			b = append(b, rest...)
			break
		}
		b = append(b, rest[:i+1]...)
		rest = rest[i+1:]
		s.mid = false
	}
	if _, err := s.w.Write(b); err != nil {
		return 0, err
	}
	return len(p), nil
}

func (s *stampWriter) atLineStart() bool { return !s.mid }
