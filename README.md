# serial

`samuelks.com/serial` is a serial port library for Go. It supports Linux, macOS, Windows, FreeBSD,
and OpenBSD, and it doesn't use cgo, so it builds with `CGO_ENABLED=0` (for example for
[gokrazy](https://gokrazy.org)).

**Status:** Linux, macOS, FreeBSD, and OpenBSD have a working termios backend, tested on
real kernels (FreeBSD and OpenBSD in qemu-test, with emulated UARTs and an FTDI adapter). The
Windows backend (overlapped I/O through the comm API) is complete but hasn't run on Windows yet. Any baud rate
works on Linux (if the driver can produce it to within 3%), macOS (through `IOSSIOSPEED`), and
Windows (if the driver accepts it). `Ports` lists ports on every platform.

On Windows, open `COM3` (or `\\.\COM3`); ports are always exclusive.

On macOS, open the `/dev/cu.*` device, not `/dev/tty.*`.

## Usage

```go
p, err := serial.Open("/dev/ttyUSB0", serial.Mode{BaudRate: 115200})
if err != nil {
	return err
}
defer p.Close()

p.SetReadDeadline(time.Now().Add(time.Second))
n, err := p.Read(buf)
if errors.Is(err, os.ErrDeadlineExceeded) {
	// no data within a second
}
```

- `Mode` holds the line settings: baud rate (any positive rate; the platform decides which it
  supports), data bits (5–8, default 8), parity (none, odd, even, mark, space), stop bits
  (1, 1.5, 2), and flow control (none, RTS/CTS, XON/XOFF, DSR/DTR on Windows).
- `Options` sets the initial DTR and RTS state, shared versus exclusive access, and whether the
  lines drop on close. `Options.Open` takes a context.
- `*Port` is an `io.ReadWriteCloser` with deadlines. A `Read` blocks until data arrives and never
  returns `(0, nil)`; `Close` unblocks a pending `Read`. Other methods: `SetMode`, `SetDTR`,
  `SetRTS`, `ModemStatus`, `Break`, `SetBreak`, `Drain`, `ResetInput`, `ResetOutput`,
  `InputWaiting`, `OutputWaiting`, `WaitModemChange`, `SyscallConn`.
- Linux only (other platforms return `ErrUnsupported`): `SetRS485`/`RS485` for RS-485 mode.
- `SetLowLatency`: on Linux, `ASYNC_LOW_LATENCY` (which sets an FTDI adapter's latency timer to
  1 ms); on macOS, `SetLowLatency(true)` sets the driver's receive latency (`IOSSDATALAT`) to
  1 µs.
- `Ports()` lists the serial ports, sorted by path, with their driver, aliases, and USB vendor
  and product IDs, serial number, strings, interface number, and location where the platform
  reports them. Linux reads sysfs, macOS the I/O Registry (through `samuelks.com/iokit`),
  Windows SetupAPI, and FreeBSD the device sysctls. OpenBSD lists only the `/dev/cua*` devices.
- Errors are `*PortError` values that wrap the cause. Check them with `errors.Is` against
  `ErrUnsupported`, `ErrInvalidMode`, `ErrBusy`, `ErrNotFound`, `ErrNotSerial`, `ErrDisconnected`,
  `os.ErrClosed`, and `os.ErrDeadlineExceeded`.

## Commands

```sh
go install samuelks.com/serial/cmd/...@latest
```

A port argument is a device path, a Windows name such as `COM3`, or a USB `vid:pid[:serial]`
such as `0403:6001:A12345`. serialterm and serialbridge take `-baud`, `-data`, `-parity`,
`-stop`, and `-flow`, and `-dtr`/`-rts` to set those lines on open (otherwise the driver's
setting stays). Each command's `-h` describes it, with examples and its flags in groups.

- `lsserial` lists ports as a table; `-v` shows every field, `-json` prints JSON, and `-usb`,
  `-vid`, `-pid`, and `-serial` filter.
- `serialterm [port]` is a terminal. With no port it opens the only USB serial port. Type
  Ctrl-] then `?` for the menu: quit, toggle DTR or RTS, send a break, set the baud rate, show
  the port and modem status, toggle local echo or a hex dump of received data. `-log file`
  appends received data with a timestamp on each line; `-imap` and `-omap` translate line
  endings. If the device is unplugged, it waits and reconnects with the same settings.
- `serialbridge port` shares a port over TCP (`-listen :7000`), one client at a time
  (`-second reject|replace`). `-protocol raw` passes bytes through; `-protocol rfc2217` speaks
  telnet with the RFC 2217 COM-PORT-OPTION, so clients such as pyserial
  (`rfc2217://host:7000`) can change the baud rate and line settings, set DTR, RTS and break,
  purge buffers, and see the modem lines. The port opens when a client connects and reopens if
  the device is unplugged and comes back.
  - `-connect host:port` connects to a server instead of listening, and reconnects when the
    connection ends.
  - `-second share` (raw only) serves any number of clients at once, up to `-max`: they all
    receive what the port sends, and the port stays open while the bridge runs.
  - `-pty link` (Unix, raw only) uses a new pseudo-terminal instead of a port and symlinks it
    from `link`, so a program that expects a serial port talks to the network. The mode flags
    set the pty's initial termios; changes the program makes aren't passed on.

  The raw protocol matches remserial's, so either works on each end. To use a remote port as a
  local one:

  ```sh
  serialbridge -listen :7000 -baud 9600 /dev/ttyUSB0      # on the machine with the port
  serialbridge -connect host:7000 -pty /tmp/remoteserial  # where the program runs
  ```

  Connecting two ports over the network uses `-connect` with a port on one side. For a console
  server, run one `serialbridge -second share` per port and reach each with `telnet host port`
  or `nc`.

## Development

```sh
go test ./...
scripts/check.sh   # goimports, go fix, tests, vet + build for every target, golangci-lint
```

The unix tests run against a pty, so they need no hardware. To run them under a real Linux,
FreeBSD, or OpenBSD kernel on another architecture, use qemu-test:

```sh
qemu-test test -arch s390x -- -v .
qemu-test test -os freebsd -arch amd64 -- -v .
qemu-test test -os openbsd -arch arm64 -- -v ./...
```

`run-qemu-tests.sh` runs the driver tests in `internal/qemutest` (build tag `qemu`) against
QEMU-emulated hardware: a 16550 UART looped back to itself, two cross-connected UARTs, an
emulated FTDI adapter (`ftdi_sio` on Linux, `uftdi` on the BSDs), and that adapter plugged and
unplugged while a read is pending. `ARCHES` and `OSES` select the guests:

```sh
./run-qemu-tests.sh
ARCHES="amd64 arm64 ppc64 s390x" ./run-qemu-tests.sh
OSES="linux freebsd openbsd" ARCHES="amd64 arm64" ./run-qemu-tests.sh
```

QEMU can't check real baud timing or most modem-line behavior: its chardevs carry only data,
so the Linux UART tests reach DTR/RTS → DSR/CTS through the 8250's own loopback mode, and RTS/CTS
flow control, DCD and RI need hardware. FreeBSD has no driver for QEMU's PCI UART, so its UART
scenarios use ISA UARTs and run only on amd64. OpenBSD's do too: its arm64 kernel has no driver
for the PCI UART, and on amd64 the firmware takes a PCI UART as its console.

Hardware tests run against a real port. They only read, so any device can be attached:

```sh
SERIAL_TEST_PORT=/dev/cu.usbserial-1410 go test -tags serialhw -run HW .
```

On macOS, reading the termios back (`TIOCGETA`) doesn't show RTS/CTS or XON/XOFF flow control
even when it is on: the serial layer hands those flags to the driver, and Apple's USB serial
drivers don't report them back.

## License

MIT. See [LICENSE](LICENSE).
