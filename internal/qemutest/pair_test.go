//go:build qemu && (linux || freebsd || openbsd)

package qemutest

import (
	"sync"
	"testing"
	"time"

	"samuelks.com/serial"
)

// The pair scenario has two UARTs (a pci-serial-2x on Linux, two isa-serial on the BSDs)
// cross-connected through UDP chardevs. QEMU chardevs carry only data, so the modem lines aren't connected.

func TestPairBothWays(t *testing.T) {
	scenario(t, "pair")
	ports := needPorts(t, 2)
	m := serial.Mode{BaudRate: 115200}
	a, b := open(t, ports[0], m), open(t, ports[1], m)
	var wg sync.WaitGroup
	wg.Go(func() { roundTrip(t, a, b, pattern(32768), 30*time.Second) })
	wg.Go(func() { roundTrip(t, b, a, pattern(32768)[1:], 30*time.Second) })
	wg.Wait()
}

// TestPairXONXOFF checks that XON/XOFF reaches the kernel: an XOFF from b stops a's output
// until b sends XON.
func TestPairXONXOFF(t *testing.T) {
	scenario(t, "pair")
	ports := needPorts(t, 2)
	a := open(t, ports[0], serial.Mode{BaudRate: 115200, FlowControl: serial.XONXOFF})
	b := open(t, ports[1], serial.Mode{BaudRate: 115200})

	if _, err := b.Write([]byte{0x13}); err != nil { // XOFF
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	if _, err := a.Write([]byte("held")); err != nil {
		t.Fatal(err)
	}
	expectQuiet(t, b, 300*time.Millisecond)
	if q, err := a.OutputWaiting(); err != nil || q != 4 {
		t.Errorf("OutputWaiting while stopped = %d, %v; want 4", q, err)
	}
	if _, err := b.Write([]byte{0x11}); err != nil { // XON
		t.Fatal(err)
	}
	if got := readN(t, b, 4, 5*time.Second); string(got) != "held" {
		t.Errorf("after XON got %q", got)
	}
	// a consumed the flow control characters instead of passing them to its reader.
	expectQuiet(t, a, 100*time.Millisecond)

	// Without XON/XOFF, the same bytes are data.
	if err := a.SetMode(serial.Mode{BaudRate: 115200}); err != nil {
		t.Fatal(err)
	}
	roundTrip(t, b, a, []byte{0x13, 'x', 0x11}, 5*time.Second)
	roundTrip(t, a, b, []byte("free"), 5*time.Second)
}
