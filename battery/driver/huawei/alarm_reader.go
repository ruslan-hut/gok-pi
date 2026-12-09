package huawei

import (
	"context"
	"errors"
	"fmt"
	"gok-pi/battery/entity"
	"gok-pi/internal/lib/sl"
	"gok-pi/internal/modbus"
	"log/slog"
	"strconv"
	"strings"
	"time"
)

const (
	// alarmInterval is how often the alarm words are read. Alarms change far
	// more slowly than power, and each read costs a request per word block on
	// the logger and on every cabinet.
	alarmInterval = time.Minute
	// deviceListInterval is how often the logger's device list is re-read to
	// find the cabinets, so a cabinet that is added or re-addressed is picked up.
	deviceListInterval = time.Hour

	loggerDevice = "SmartLogger"
)

// essUnit is one LUNA2000B cabinet behind the logger.
type essUnit struct {
	unit uint8
	esn  string
}

// alarmState is what the driver remembers between polls about alarms.
type alarmState struct {
	ess      []essUnit
	essKnown bool
	essAt    time.Time

	active []entity.VendorAlarm // last successful read; nil until there is one
	readAt time.Time
	failed bool // the last read failed: logged once per run of failures
}

// isESS reports whether a device-list entry is a battery cabinet with a unit
// of its own. A cabinet listed at device ID 0 (as the logger did before the
// logical addresses were set, see doc/huawei-integration.md) cannot be
// addressed and is skipped.
func isESS(d Device) bool {
	return d.DeviceID > 0 && d.DeviceID <= maxUnit && strings.HasPrefix(strings.ToUpper(d.Model), "LUNA2000")
}

// essUnits picks the cabinets out of the logger's device list.
func essUnits(devices []Device) []essUnit {
	var out []essUnit
	for _, d := range devices {
		if isESS(d) {
			out = append(out, essUnit{unit: uint8(d.DeviceID), esn: d.ESN})
		}
	}
	return out
}

// alarms returns the active alarms, re-reading them once alarmInterval has
// passed. It returns nil when they could not be read: the caller must not
// mistake a failed read for "no alarms". The reads get their own deadline, not
// what is left of the power reading's.
func (d *Driver) alarms(now time.Time) []entity.VendorAlarm {
	st := &d.alarm
	if !st.readAt.IsZero() && now.Sub(st.readAt) < alarmInterval {
		if st.failed {
			return nil
		}
		return st.active
	}
	st.readAt = now

	ctx, cancel := context.WithTimeout(context.Background(), statusTimeout)
	defer cancel()

	if !st.essKnown || now.Sub(st.essAt) >= deviceListInterval {
		if err := d.discoverESS(ctx, now); err != nil && !st.essKnown {
			d.alarmReadFailed(err)
			return nil
		}
	}

	active, err := d.readAlarms(ctx)
	if err != nil {
		d.alarmReadFailed(err)
		return nil
	}
	if st.failed {
		d.log.Info("alarm words readable again")
	}
	st.failed = false
	st.active = active
	return active
}

func (d *Driver) alarmReadFailed(err error) {
	if !d.alarm.failed {
		d.log.Warn("reading alarm words", sl.Err(err))
	}
	d.alarm.failed = true
}

// discoverESS reads the logger's device list. A failure keeps the previous
// list, so one lost request does not hide the cabinets' alarms.
func (d *Driver) discoverESS(ctx context.Context, now time.Time) error {
	objects, err := d.client.ReadDeviceID(ctx, loggerUnit, modbus.ReadDevIDList, modbus.ObjectDeviceCount)
	if err != nil {
		return fmt.Errorf("reading device list: %w", err)
	}
	_, devices := ParseDeviceList(objects)
	ess := essUnits(devices)

	st := &d.alarm
	if !st.essKnown || !sameUnits(st.ess, ess) {
		units := make([]string, len(ess))
		for i, u := range ess {
			units[i] = strconv.Itoa(int(u.unit))
		}
		d.log.Info("battery cabinets found", slog.String("units", strings.Join(units, ",")))
	}
	st.ess, st.essKnown, st.essAt = ess, true, now
	return nil
}

func sameUnits(a, b []essUnit) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// readAlarms reads the logger's alarm words and every cabinet's. Any failed
// read fails the whole set: a partial list would end the alarms of the device
// that did not answer.
func (d *Driver) readAlarms(ctx context.Context) ([]entity.VendorAlarm, error) {
	// Without a cabinet the cabinets' alarms are unknown, not absent: a list of
	// the logger's alone would end every cabinet alarm on the control server.
	if len(d.alarm.ess) == 0 {
		return nil, errors.New("no battery cabinet in the logger's device list")
	}
	words, err := d.readWords(ctx, loggerUnit, LoggerAlarmWords[:])
	if err != nil {
		return nil, fmt.Errorf("logger: %w", err)
	}
	out := vendorAlarms(loggerDevice, ActiveLoggerAlarms(words))

	for _, u := range d.alarm.ess {
		words, err := d.readWords(ctx, u.unit, AlarmWords[:])
		if err != nil {
			return nil, fmt.Errorf("cabinet unit %d: %w", u.unit, err)
		}
		out = append(out, vendorAlarms(essDevice(u.unit), ActiveAlarms(words))...)
	}
	return out, nil
}

func essDevice(unit uint8) string { return "ESS " + strconv.Itoa(int(unit)) }

// vendorAlarms converts decoded alarms for the telemetry, dropping the bits
// the vendor left reserved. The result is never nil: an empty list is the
// statement "no alarms".
func vendorAlarms(device string, alarms []Alarm) []entity.VendorAlarm {
	out := make([]entity.VendorAlarm, 0, len(alarms))
	for _, a := range alarms {
		if a.Reserved() {
			continue
		}
		out = append(out, entity.VendorAlarm{
			Device: device,
			Code:   a.Code(),
			Level:  vendorLevel(a.Level),
			Name:   a.Label(),
		})
	}
	return out
}

// vendorLevel maps the table's severity onto the telemetry's. An adaptable DI
// alarm has the severity its port was configured with, which the register does
// not tell; it is reported as a warning.
func vendorLevel(l Level) string {
	switch l {
	case LevelMajor:
		return entity.AlarmLevelMajor
	case LevelMinor:
		return entity.AlarmLevelMinor
	case LevelWarning, LevelAdaptable:
		return entity.AlarmLevelWarning
	default:
		return ""
	}
}

// readWords reads Bits16 registers as raw words, keyed by address.
func (d *Driver) readWords(ctx context.Context, unit uint8, regs []Register) (map[uint16]uint16, error) {
	out := make(map[uint16]uint16, len(regs))
	for _, b := range Blocks(regs, 0) {
		words, err := d.client.ReadHoldingRegisters(ctx, unit, b.Addr, b.Count)
		if err != nil {
			return nil, fmt.Errorf("block %d+%d: %w", b.Addr, b.Count, err)
		}
		for _, r := range regs {
			if w, ok := b.Extract(words, r); ok && len(w) == 1 {
				out[r.Addr] = w[0]
			}
		}
	}
	// A word left out would read as "no alarms" and end what it carries.
	if len(out) != len(regs) {
		return nil, fmt.Errorf("read %d of %d alarm words", len(out), len(regs))
	}
	return out, nil
}
