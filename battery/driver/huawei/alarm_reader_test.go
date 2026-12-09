package huawei

import (
	"gok-pi/battery/entity"
	"gok-pi/internal/modbus"
	"gok-pi/internal/modbus/modbussim"
	"reflect"
	"testing"
	"time"
)

func codes(alarms []entity.VendorAlarm) []string {
	out := make([]string, len(alarms))
	for i, a := range alarms {
		out[i] = a.Key() + " " + a.Level
	}
	return out
}

func TestVendorAlarmsFromWords(t *testing.T) {
	tests := []struct {
		name   string
		device string
		logger bool
		words  map[uint16]uint16
		want   []string
	}{
		{name: "no alarms", device: "ESS 5", words: map[uint16]uint16{32133: 0, 32134: 0}, want: []string{}},
		{name: "one cabinet alarm", device: "ESS 5", words: map[uint16]uint16{32133: 1 << 5}, want: []string{"ESS 5/3105 "}},
		{
			name: "several at once across words", device: "ESS 6",
			words: map[uint16]uint16{32133: 1<<0 | 1<<8, 32134: 1 << 0},
			want:  []string{"ESS 6/3100 ", "ESS 6/3108 ", "ESS 6/3116 "},
		},
		{name: "reserved bit dropped", device: "ESS 5", words: map[uint16]uint16{32137: 1 << 4}, want: []string{}},
		{name: "undocumented bit ignored", device: "ESS 5", words: map[uint16]uint16{32133: 1 << 10}, want: []string{}},
		{
			name: "logger levels", device: "SmartLogger", logger: true,
			words: map[uint16]uint16{50000: 1 << 3, 50001: 1 << 5, 50007: 1 << 14},
			want:  []string{"SmartLogger/1100-4 major", "SmartLogger/1107-1 warning", "SmartLogger/1166-1 minor"},
		},
		{
			name: "logger bit with two claimants reports both", device: "SmartLogger", logger: true,
			words: map[uint16]uint16{50005: 1 << 13},
			want:  []string{"SmartLogger/1141-2 minor", "SmartLogger/1142-5 major"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var decoded []Alarm
			if tt.logger {
				decoded = ActiveLoggerAlarms(tt.words)
			} else {
				decoded = ActiveAlarms(tt.words)
			}
			got := vendorAlarms(tt.device, decoded)
			if got == nil {
				t.Fatal("vendorAlarms returned nil; an empty read must be an empty list")
			}
			if !reflect.DeepEqual(codes(got), tt.want) {
				t.Errorf("got %v, want %v", codes(got), tt.want)
			}
		})
	}
}

func TestVendorAlarmLabel(t *testing.T) {
	got := vendorAlarms(loggerDevice, ActiveLoggerAlarms(map[uint16]uint16{50000: 1 << 4}))
	want := entity.VendorAlarm{
		Device: "SmartLogger", Code: "1100-5", Level: "major",
		Name: "Abnormal Active Schedule: no or abnormal remote dispatch commands",
	}
	if len(got) != 1 || got[0] != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestESSUnits(t *testing.T) {
	devices := []Device{
		{Model: "Smart Logger", DeviceID: 0},
		{Model: "SUN2000-50KTL-M3", DeviceID: 2},
		{Model: "PowerMeter", DeviceID: 3},
		{Model: "LUNA2000B-V2", DeviceID: 5, ESN: "BT2610479858"},
		{Model: "LUNA2000B-V2", DeviceID: 6, ESN: "BT2610378535"},
		{Model: "LUNA2000B-V2", DeviceID: 0}, // listed before logical addresses were set
	}
	want := []essUnit{{unit: 5, esn: "BT2610479858"}, {unit: 6, esn: "BT2610378535"}}
	if got := essUnits(devices); !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

// newAlarmSite is newSite plus the logger's device list, its alarm words and
// two cabinets at units 5 and 6 with all their alarm words clear.
func newAlarmSite(t *testing.T) (*modbussim.Server, *Driver) {
	t.Helper()
	s, d := newSite(t)

	s.SetObject(0x87, "\x00\x03")
	s.SetObject(0x88, "1=Smart Logger;2=V300R024C10SPC161;4=102597484606;5=0")
	s.SetObject(0x89, "1=LUNA2000B-V2;2=V200R024C00SPC400;4=BT2610479858;5=5")
	s.SetObject(0x8A, "1=LUNA2000B-V2;2=V200R024C00SPC400;4=BT2610378535;5=6")
	for _, r := range LoggerAlarmWords {
		s.Set(r.Addr, 0)
	}
	for _, unit := range []uint8{5, 6} {
		for _, r := range AlarmWords {
			s.SetUnitWords(unit, r.Addr, []uint16{0})
		}
	}

	return s, d.(*Driver)
}

func TestStatusAlarms(t *testing.T) {
	tests := []struct {
		name  string
		setup func(s *modbussim.Server)
		want  []string
	}{
		{name: "none raised", setup: func(*modbussim.Server) {}, want: []string{}},
		{
			name: "logger and both cabinets",
			setup: func(s *modbussim.Server) {
				s.Set(50001, 1<<13) // 1115-1 24V Power Failure
				s.SetUnitWords(5, 32133, []uint16{1 << 5})
				s.SetUnitWords(6, 32134, []uint16{1 << 0})
			},
			want: []string{"SmartLogger/1115-1 major", "ESS 5/3105 ", "ESS 6/3116 "},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, d := newAlarmSite(t)
			tt.setup(s)

			st, err := d.Status()
			if err != nil {
				t.Fatal(err)
			}
			if st.Alarms == nil {
				t.Fatal("Alarms = nil, want a read")
			}
			if got := codes(st.Alarms); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got %v, want %v", got, tt.want)
			}
		})
	}
}

func TestStatusAlarmsUnreadable(t *testing.T) {
	t.Run("no device list", func(t *testing.T) {
		_, d := newSite(t)
		st, err := d.Status()
		if err != nil {
			t.Fatal(err)
		}
		if st.Alarms != nil {
			t.Errorf("Alarms = %v, want nil when the cabinets are unknown", st.Alarms)
		}
	})

	t.Run("cabinet that does not answer", func(t *testing.T) {
		s, _ := newSite(t)
		s.SetObject(0x87, "\x00\x01")
		s.SetObject(0x88, "1=LUNA2000B-V2;4=BT2610479858;5=5")
		for _, r := range LoggerAlarmWords {
			s.Set(r.Addr, 0)
		}
		d, err := New(entity.BatteryConfig{Url: "modbus://" + s.Addr() + "?meter_unit=0"}, discardLog())
		if err != nil {
			t.Fatal(err)
		}
		hd := d.(*Driver)
		hd.client = modbus.New(s.Addr(), 200*time.Millisecond) // unit 5 stays silent

		st, err := hd.Status()
		if err != nil {
			t.Fatalf("a failed alarm read must not fail the reading: %v", err)
		}
		if st.Alarms != nil {
			t.Errorf("Alarms = %v, want nil", st.Alarms)
		}
	})
}

func TestAlarmsReadOnInterval(t *testing.T) {
	s, d := newAlarmSite(t)
	t0 := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)

	if got := d.alarms(t0); len(got) != 0 || got == nil {
		t.Fatalf("first read = %v, want empty", got)
	}

	s.Set(50001, 1<<13)
	before := s.Requests()
	if got := d.alarms(t0.Add(30*time.Second)); len(got) != 0 {
		t.Errorf("within the interval got %v, want the cached empty list", got)
	}
	if s.Requests() != before {
		t.Errorf("within the interval %d requests were made", s.Requests()-before)
	}

	if got := codes(d.alarms(t0.Add(alarmInterval))); !reflect.DeepEqual(got, []string{"SmartLogger/1115-1 major"}) {
		t.Errorf("after the interval got %v", got)
	}
}

func TestStatusAlarmsWithoutCabinets(t *testing.T) {
	s, _ := newSite(t)
	s.SetObject(0x87, "\x00\x01")
	s.SetObject(0x88, "1=Smart Logger;4=102597484606;5=0")
	for _, r := range LoggerAlarmWords {
		s.Set(r.Addr, 0)
	}
	d, err := New(entity.BatteryConfig{Url: "modbus://" + s.Addr() + "?meter_unit=0"}, discardLog())
	if err != nil {
		t.Fatal(err)
	}
	st, err := d.Status()
	if err != nil {
		t.Fatal(err)
	}
	if st.Alarms != nil {
		t.Errorf("Alarms = %v, want nil: without a cabinet its alarms are unknown", st.Alarms)
	}
}
