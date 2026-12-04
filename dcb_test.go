package serial

import (
	"errors"
	"math"
	"testing"
)

func TestMakeRawDCB(t *testing.T) {
	d := dcb{
		Flags:     dcbParity | dcbDsrSensitivity | dcbErrorChar | dcbNull | dcbAbortOnError | dcbDtrControlEnable,
		ErrorChar: '?', EofChar: 0x1a, EvtChar: '\n',
	}
	makeRawDCB(&d)
	want := dcb{Flags: dcbBinary | dcbTXContinueOnXoff | dcbDtrControlEnable, XonChar: xonChar, XoffChar: xoffChar}
	if d != want {
		t.Errorf("makeRawDCB = %+v, want %+v", d, want)
	}
}

func TestApplyModeDCB(t *testing.T) {
	base := dcb{Flags: dcbBinary | dcbDtrControlEnable | dcbRtsControlEnable}
	tests := []struct {
		name string
		from dcb
		mode Mode
		want dcb
	}{
		{
			name: "8N1",
			from: base,
			mode: Mode{BaudRate: 115200},
			want: dcb{BaudRate: 115200, ByteSize: 8, Flags: base.Flags},
		},
		{
			name: "7E2 custom rate",
			from: base,
			mode: Mode{BaudRate: 250000, DataBits: 7, Parity: EvenParity, StopBits: TwoStopBits},
			want: dcb{BaudRate: 250000, ByteSize: 7, Parity: dcbEvenParity, StopBits: dcbTwoStopBits, Flags: base.Flags},
		},
		{
			name: "5 bits 1.5 stop mark",
			from: base,
			mode: Mode{BaudRate: 50, DataBits: 5, Parity: MarkParity, StopBits: OnePointFiveStopBits},
			want: dcb{BaudRate: 50, ByteSize: 5, Parity: dcbMarkParity, StopBits: dcbOne5StopBits, Flags: base.Flags},
		},
		{
			name: "space odd",
			from: base,
			mode: Mode{BaudRate: 9600, Parity: SpaceParity},
			want: dcb{BaudRate: 9600, ByteSize: 8, Parity: dcbSpaceParity, Flags: base.Flags},
		},
		{
			name: "rtscts",
			from: base,
			mode: Mode{BaudRate: 1000000, FlowControl: RTSCTS},
			want: dcb{BaudRate: 1000000, ByteSize: 8, Flags: dcbBinary | dcbDtrControlEnable | dcbOutxCtsFlow | dcbRtsControlHandshake},
		},
		{
			// RTS/CTS → none: RTS goes back to asserted instead of staying under the driver.
			name: "rtscts off",
			from: dcb{Flags: dcbBinary | dcbOutxCtsFlow | dcbRtsControlHandshake | dcbDtrControlDisable},
			mode: Mode{BaudRate: 9600},
			want: dcb{BaudRate: 9600, ByteSize: 8, Flags: dcbBinary | dcbRtsControlEnable | dcbDtrControlDisable},
		},
		{
			name: "xonxoff",
			from: base,
			mode: Mode{BaudRate: 9600, FlowControl: XONXOFF},
			want: dcb{BaudRate: 9600, ByteSize: 8, Flags: base.Flags | dcbOutX | dcbInX, XonLim: xonLimit, XoffLim: xoffLimit},
		},
		{
			name: "dsrdtr",
			from: base,
			mode: Mode{BaudRate: 9600, FlowControl: DSRDTR},
			want: dcb{BaudRate: 9600, ByteSize: 8, Flags: dcbBinary | dcbRtsControlEnable | dcbOutxDsrFlow | dcbDtrControlHandshake},
		},
		{
			name: "dsrdtr to rtscts",
			from: dcb{Flags: dcbBinary | dcbOutxDsrFlow | dcbDtrControlHandshake | dcbRtsControlDisable},
			mode: Mode{BaudRate: 9600, FlowControl: RTSCTS},
			want: dcb{BaudRate: 9600, ByteSize: 8, Flags: dcbBinary | dcbDtrControlEnable | dcbOutxCtsFlow | dcbRtsControlHandshake},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := tt.from
			if err := applyModeDCB(&d, tt.mode); err != nil {
				t.Fatal(err)
			}
			if d != tt.want {
				t.Errorf("got  %+v\nwant %+v", d, tt.want)
			}
		})
	}
}

func TestApplyModeDCBRateTooHigh(t *testing.T) {
	if math.MaxInt == math.MaxInt32 {
		t.Skip("int can't hold the rate")
	}
	d := dcb{Flags: dcbBinary}
	before := d
	var rate int64 = math.MaxUint32 + 1
	if err := applyModeDCB(&d, Mode{BaudRate: int(rate)}); !errors.Is(err, ErrUnsupported) {
		t.Errorf("applyModeDCB = %v, want ErrUnsupported", err)
	}
	if d != before {
		t.Error("failed applyModeDCB changed the DCB")
	}
}

func TestSetLineControl(t *testing.T) {
	d := dcb{Flags: dcbBinary | dcbDtrControlEnable | dcbRtsControlEnable}
	for _, step := range []struct {
		dtr  bool
		on   bool
		want uint32
	}{
		{true, false, dcbBinary | dcbDtrControlDisable | dcbRtsControlEnable},
		{false, false, dcbBinary | dcbDtrControlDisable | dcbRtsControlDisable},
		{true, true, dcbBinary | dcbDtrControlEnable | dcbRtsControlDisable},
		{false, true, dcbBinary | dcbDtrControlEnable | dcbRtsControlEnable},
	} {
		set := setRTSControl
		if step.dtr {
			set = setDTRControl
		}
		if err := set(&d, step.on); err != nil {
			t.Fatal(err)
		}
		if d.Flags != step.want {
			t.Errorf("flags = %#x, want %#x", d.Flags, step.want)
		}
	}

	hs := dcb{Flags: dcbRtsControlHandshake | dcbDtrControlHandshake}
	if err := setRTSControl(&hs, false); !errors.Is(err, ErrUnsupported) {
		t.Errorf("setRTSControl under RTS/CTS = %v, want ErrUnsupported", err)
	}
	if err := setDTRControl(&hs, false); !errors.Is(err, ErrUnsupported) {
		t.Errorf("setDTRControl under DSR/DTR = %v, want ErrUnsupported", err)
	}
	if hs.Flags != dcbRtsControlHandshake|dcbDtrControlHandshake {
		t.Error("a refused change modified the flags")
	}
}

func TestPortTimeouts(t *testing.T) {
	to := portTimeouts()
	if to.ReadIntervalTimeout != math.MaxUint32 || to.ReadTotalTimeoutMultiplier != math.MaxUint32 {
		t.Errorf("read interval and multiplier = %#x, %#x; want MAXDWORD", to.ReadIntervalTimeout, to.ReadTotalTimeoutMultiplier)
	}
	// MAXDWORD would make ReadFile return at once; the top bit breaks CH340 drivers.
	if c := to.ReadTotalTimeoutConstant; c == 0 || c == math.MaxUint32 || c&0x80000000 != 0 {
		t.Errorf("ReadTotalTimeoutConstant = %#x", c)
	}
	if to.WriteTotalTimeoutConstant != 0 || to.WriteTotalTimeoutMultiplier != 0 {
		t.Error("writes have a timeout")
	}
}
