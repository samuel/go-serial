package serial_test

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"time"

	"samuelks.com/serial"
)

func Example() {
	p, err := serial.Open("/dev/ttyUSB0", serial.Mode{BaudRate: 115200})
	if err != nil {
		log.Fatal(err)
	}
	defer p.Close() //nolint:errcheck // example

	if _, err := p.Write([]byte("AT\r")); err != nil {
		log.Fatal(err)
	}
	if err := p.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		log.Fatal(err)
	}
	buf := make([]byte, 64)
	n, err := p.Read(buf)
	if errors.Is(err, os.ErrDeadlineExceeded) {
		fmt.Println("no reply")
		return
	} else if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("%q\n", buf[:n])
}

func ExampleOptions_Open() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	off := false
	o := serial.Options{DTR: &off, RTS: &off} // don't reset a board that resets on DTR
	p, err := o.Open(ctx, "/dev/ttyACM0", serial.Mode{BaudRate: 1000000, FlowControl: serial.RTSCTS})
	if err != nil {
		log.Fatal(err)
	}
	defer p.Close() //nolint:errcheck // example
	fmt.Println(p.Mode())
}

func ExampleMode_String() {
	m := serial.Mode{BaudRate: 9600, DataBits: 7, Parity: serial.EvenParity}
	fmt.Println(m)
	// Output: 9600 7E1
}
