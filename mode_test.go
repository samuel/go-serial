package serial

import (
	"errors"
	"testing"
	"time"
)

func TestModeValidate(t *testing.T) {
	tests := []struct {
		name  string
		mode  Mode
		valid bool
	}{
		{"defaults", Mode{BaudRate: 9600}, true},
		{"non-standard rate", Mode{BaudRate: 1000000}, true},
		{"zero rate", Mode{}, false},
		{"negative rate", Mode{BaudRate: -1}, false},
		{"5 data bits", Mode{BaudRate: 9600, DataBits: 5}, true},
		{"4 data bits", Mode{BaudRate: 9600, DataBits: 4}, false},
		{"9 data bits", Mode{BaudRate: 9600, DataBits: 9}, false},
		{"space parity", Mode{BaudRate: 9600, Parity: SpaceParity}, true},
		{"bad parity", Mode{BaudRate: 9600, Parity: SpaceParity + 1}, false},
		{"negative parity", Mode{BaudRate: 9600, Parity: -1}, false},
		{"two stop bits", Mode{BaudRate: 9600, StopBits: TwoStopBits}, true},
		{"bad stop bits", Mode{BaudRate: 9600, StopBits: TwoStopBits + 1}, false},
		{"1.5 stop bits with 5 data bits", Mode{BaudRate: 9600, DataBits: 5, StopBits: OnePointFiveStopBits}, true},
		{"1.5 stop bits with 8 data bits", Mode{BaudRate: 9600, StopBits: OnePointFiveStopBits}, false},
		{"dsrdtr", Mode{BaudRate: 9600, FlowControl: DSRDTR}, true},
		{"bad flow control", Mode{BaudRate: 9600, FlowControl: DSRDTR + 1}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.mode.Validate()
			if tt.valid && err != nil {
				t.Fatalf("Validate() = %v, want nil", err)
			}
			if !tt.valid && !errors.Is(err, ErrInvalidMode) {
				t.Fatalf("Validate() = %v, want ErrInvalidMode", err)
			}
		})
	}
}

func TestModeString(t *testing.T) {
	tests := []struct {
		mode Mode
		want string
	}{
		{Mode{BaudRate: 115200}, "115200 8N1"},
		{Mode{BaudRate: 9600, DataBits: 7, Parity: EvenParity, StopBits: TwoStopBits}, "9600 7E2"},
		{Mode{BaudRate: 300, DataBits: 5, Parity: MarkParity, StopBits: OnePointFiveStopBits}, "300 5M1.5"},
		{Mode{BaudRate: 1000000, Parity: OddParity, FlowControl: RTSCTS}, "1000000 8O1 rtscts"},
		{Mode{BaudRate: 1200, Parity: SpaceParity, FlowControl: XONXOFF}, "1200 8S1 xonxoff"},
	}
	for _, tt := range tests {
		if got := tt.mode.String(); got != tt.want {
			t.Errorf("%#v.String() = %q, want %q", tt.mode, got, tt.want)
		}
	}
}

func TestEnumStrings(t *testing.T) {
	tests := []struct {
		got, want string
	}{
		{NoParity.String(), "none"},
		{OddParity.String(), "odd"},
		{EvenParity.String(), "even"},
		{MarkParity.String(), "mark"},
		{SpaceParity.String(), "space"},
		{Parity(9).String(), "Parity(9)"},
		{OneStopBit.String(), "1"},
		{OnePointFiveStopBits.String(), "1.5"},
		{TwoStopBits.String(), "2"},
		{StopBits(9).String(), "StopBits(9)"},
		{NoFlowControl.String(), "none"},
		{RTSCTS.String(), "rtscts"},
		{XONXOFF.String(), "xonxoff"},
		{DSRDTR.String(), "dsrdtr"},
		{FlowControl(9).String(), "FlowControl(9)"},
	}
	for _, tt := range tests {
		if tt.got != tt.want {
			t.Errorf("got %q, want %q", tt.got, tt.want)
		}
	}
}

func TestCharTime(t *testing.T) {
	tests := []struct {
		mode Mode
		want time.Duration
	}{
		{Mode{BaudRate: 10000}, time.Millisecond},                                            // 10 bits
		{Mode{BaudRate: 12000, Parity: EvenParity, StopBits: TwoStopBits}, time.Millisecond}, // 12 bits
		{Mode{BaudRate: 7000, DataBits: 5}, time.Millisecond},                                // 7 bits
	}
	for _, tt := range tests {
		if got := charTime(tt.mode); got != tt.want {
			t.Errorf("charTime(%v) = %v, want %v", tt.mode, got, tt.want)
		}
	}
}

func TestCheckSpeedSet(t *testing.T) {
	tests := []struct {
		rate int
		got  int64
		ok   bool
	}{
		{115200, 115200, true},
		{115200, 0, true},       // not reported
		{115200, 117647, true},  // +2.1%
		{115200, 111111, false}, // -3.5%
		{250000, 9600, false},   // driver kept the old rate
		{3000000, 3000000, true},
	}
	for _, tt := range tests {
		err := checkSpeedSet(tt.rate, tt.got)
		if tt.ok && err != nil {
			t.Errorf("checkSpeedSet(%d, %d) = %v", tt.rate, tt.got, err)
		}
		if !tt.ok && !errors.Is(err, ErrUnsupported) {
			t.Errorf("checkSpeedSet(%d, %d) = %v, want ErrUnsupported", tt.rate, tt.got, err)
		}
	}
}
