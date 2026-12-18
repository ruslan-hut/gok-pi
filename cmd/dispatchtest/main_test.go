package main

import (
	"bytes"
	"context"
	"encoding/csv"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"gok-pi/battery/driver/huawei"
	"gok-pi/internal/modbus/modbussim"
)

const meterUnit = 3

func init() {
	tick = 20 * time.Millisecond
	settle = 60 * time.Millisecond
}

// newLogger seeds a simulator with the logged registers as the Pedernoso logger
// read them: 40381 never set, 41889 and 40737 at 6 (Export Limitation).
func newLogger(t *testing.T) *modbussim.Server {
	t.Helper()

	srv, err := modbussim.New(nil)
	if err != nil {
		t.Fatalf("start simulator: %v", err)
	}
	t.Cleanup(func() { _ = srv.Close() })

	srv.SetWords(40381, []uint16{0x7FFF, 0xFFFF})
	srv.SetWords(40738, []uint16{0, 550})
	srv.SetWords(40392, []uint16{0, 0})
	srv.SetWords(30014, []uint16{0, 0})
	srv.Set(40515, 512)
	srv.Set(41889, 6)
	srv.Set(40737, 6)
	srv.SetUnitWords(meterUnit, 32278, []uint16{0, 1500})

	return srv
}

type write struct{ addr, value uint16 }

// record collects every register a write stores, in order.
func record(srv *modbussim.Server) func() []write {
	var (
		mu  sync.Mutex
		got []write
	)
	srv.OnWrite(func(addr, value uint16) uint16 {
		mu.Lock()
		defer mu.Unlock()
		got = append(got, write{addr, value})

		return value
	})

	return func() []write {
		mu.Lock()
		defer mu.Unlock()

		return slices.Clone(got)
	}
}

func runLogger(t *testing.T, srv *modbussim.Server, extra ...string) (string, [][]string, error) {
	t.Helper()

	logPath := filepath.Join(t.TempDir(), "run.csv")
	args := append([]string{"-addr", srv.Addr(), "-log", logPath, "-duration", "200ms", "-tail", "60ms"}, extra...)
	var out bytes.Buffer

	err := run(context.Background(), context.Background(), args, &out)

	var rows [][]string
	if f, ferr := os.Open(logPath); ferr == nil {
		defer func() { _ = f.Close() }()
		rows, _ = csv.NewReader(f).ReadAll()
	}

	return out.String(), rows, err
}

func phases(rows [][]string) []string {
	var ps []string
	for _, r := range rows[1:] {
		if len(ps) == 0 || ps[len(ps)-1] != r[2] {
			ps = append(ps, r[2])
		}
	}

	return ps
}

func TestDryRunWritesNothing(t *testing.T) {
	srv := newLogger(t)

	out, rows, err := runLogger(t, srv, "-power", "10")

	if err != nil {
		t.Fatalf("run() error = %v\n%s", err, out)
	}
	if !strings.Contains(out, "dry run") || !strings.Contains(out, "40381=unset") {
		t.Errorf("output missing the dry run or the unset setpoint\n%s", out)
	}
	if rows != nil {
		t.Errorf("dry run wrote a log: %v", rows)
	}
	if n := srv.Writes(); n != 0 {
		t.Errorf("simulator saw %d writes, want 0", n)
	}
}

func TestLogOnly(t *testing.T) {
	srv := newLogger(t)

	out, rows, err := runLogger(t, srv)

	if err != nil {
		t.Fatalf("run() error = %v\n%s", err, out)
	}
	if n := srv.Writes(); n != 0 {
		t.Errorf("simulator saw %d writes, want 0", n)
	}
	if len(rows) < 3 {
		t.Fatalf("log has %d rows, want a header and samples", len(rows))
	}
	want := []string{"time_utc", "elapsed_s", "phase", "40381_kW", "40738_kW", "40392_kW", "30014_kW", "40515_%", "32278_kW", "41889", "40737"}
	if !slices.Equal(rows[0], want) {
		t.Errorf("header = %v, want %v", rows[0], want)
	}
	if got := rows[1][3:]; !slices.Equal(got, []string{"40381=unset", "40738=55kW", "40392=0kW", "30014=0kW", "40515=51.2%", "32278=1.5kW", "41889=6", "40737=6"}) {
		t.Errorf("first sample = %v", got)
	}
	if got := phases(rows); !slices.Equal(got, []string{"read"}) {
		t.Errorf("phases = %v, want [read]", got)
	}
}

func TestSetpointIsRefreshedAndRestored(t *testing.T) {
	srv := newLogger(t)
	writes := record(srv)

	out, rows, err := runLogger(t, srv, "-power", "-10", "-yes")

	if err != nil {
		t.Fatalf("run() error = %v\n%s", err, out)
	}
	got := writes()
	// -10 kW in 0.1 kW is -100: 0xFFFF 0xFF9C, one write of two words per tick.
	var setpoints int
	for i := 0; i+1 < len(got)-2; i += 2 {
		if got[i] != (write{40381, 0xFFFF}) || got[i+1] != (write{40382, 0xFF9C}) {
			t.Fatalf("write %d = %v %v, want -10 kW", i/2, got[i], got[i+1])
		}
		setpoints++
	}
	if setpoints < 5 {
		t.Errorf("setpoint written %d times in 200 ms at a 20 ms tick", setpoints)
	}
	if tail := got[len(got)-2:]; !slices.Equal(tail, []write{{40381, 0x7FFF}, {40382, 0xFFFF}}) {
		t.Errorf("last write = %v, want the original 0x7FFFFFFF", tail)
	}
	if !strings.Contains(out, "restored ESS active power setpoint (kW)@40381 = unset") {
		t.Errorf("output missing the restore\n%s", out)
	}
	if got := phases(rows); !slices.Equal(got, []string{"write", "after"}) {
		t.Errorf("phases = %v, want [write after]", got)
	}
	if rows[1][3] != "40381=-10kW" {
		t.Errorf("first sample reads %s, want the setpoint", rows[1][3])
	}
}

func TestMethodSwitchedAndRestored(t *testing.T) {
	srv := newLogger(t)
	writes := record(srv)

	out, _, err := runLogger(t, srv, "-method", "4", "-power", "-10", "-yes")

	if err != nil {
		t.Fatalf("run() error = %v\n%s", err, out)
	}
	got := writes()
	if got[0] != (write{41889, huawei.ControlModeRemote}) {
		t.Errorf("first write = %v, want 41889 = 4", got[0])
	}
	if tail := got[len(got)-3:]; !slices.Equal(tail, []write{{41889, huawei.ControlModeLimitedPower}, {40381, 0x7FFF}, {40382, 0xFFFF}}) {
		t.Errorf("restore writes = %v, want 41889 back to 6, then the setpoint", tail)
	}
}

func TestStopWritesKeepsReading(t *testing.T) {
	srv := newLogger(t)
	writes := record(srv)

	out, rows, err := runLogger(t, srv, "-power", "10", "-stop-writes-after", "60ms", "-yes")

	if err != nil {
		t.Fatalf("run() error = %v\n%s", err, out)
	}
	if got := phases(rows); !slices.Equal(got, []string{"write", "stopped", "after"}) {
		t.Errorf("phases = %v, want [write stopped after]", got)
	}
	var written int
	for _, r := range rows[1:] {
		if r[2] == "write" {
			written++
		}
	}
	// Two words per setpoint write, plus the two-word restore.
	if n, want := len(writes())/2-1, written; n != want {
		t.Errorf("setpoint written %d times, want %d: one per write-phase sample", n, want)
	}
}

func TestInterruptRestores(t *testing.T) {
	srv := newLogger(t)
	ctx, cancel := context.WithTimeout(context.Background(), 70*time.Millisecond)
	defer cancel()
	var out bytes.Buffer
	logPath := filepath.Join(t.TempDir(), "run.csv")

	err := run(ctx, context.Background(), []string{"-addr", srv.Addr(), "-log", logPath, "-power", "10", "-method", "4", "-tail", "60ms", "-yes"}, &out)

	if err != nil && !strings.Contains(err.Error(), "context deadline exceeded") {
		t.Fatalf("run() error = %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "wrote Active power control method@41889 = 6") ||
		!strings.Contains(out.String(), "read back 41889 = 6, 40737 = 6") ||
		!strings.Contains(out.String(), "restored ESS active power setpoint (kW)@40381 = unset") {
		t.Errorf("an interrupted run must restore both registers\n%s", out.String())
	}
	if !strings.Contains(out.String(), "after") {
		t.Errorf("an interrupted run must still tail\n%s", out.String())
	}
}

func TestDeniedWrite(t *testing.T) {
	srv := newLogger(t)
	srv.DenyWrites(true)

	_, _, err := runLogger(t, srv, "-power", "10", "-yes")

	if err == nil || !strings.Contains(err.Error(), "whitelist") {
		t.Errorf("run() error = %v, want a whitelist hint", err)
	}
}

func TestParseRefuses(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want string
	}{
		{"no address", []string{"-power", "10"}, "-addr"},
		{"too much power", []string{"-addr", "x", "-power", "20.1"}, "exceeds"},
		{"too much charge", []string{"-addr", "x", "-power", "-25"}, "exceeds"},
		{"not a number", []string{"-addr", "x", "-power", "NaN"}, "not a number"},
		{"unknown method", []string{"-addr", "x", "-method", "5"}, "allowed"},
		{"too long", []string{"-addr", "x", "-power", "1", "-duration", "31m"}, "-duration"},
		{"stop without power", []string{"-addr", "x", "-method", "4", "-stop-writes-after", "10s"}, "needs -power"},
		{"stop after the end", []string{"-addr", "x", "-power", "1", "-stop-writes-after", "120s"}, "inside -duration"},
		{"unknown final method", []string{"-addr", "x", "-final-method", "5"}, "allowed"},
		{"negative tail", []string{"-addr", "x", "-tail", "-1s"}, "-tail"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := parse(tt.args, &bytes.Buffer{})
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("parse() error = %v, want it to mention %q", err, tt.want)
			}
		})
	}
}

func TestDroppedSentinelFallsBackToZero(t *testing.T) {
	srv := newLogger(t)
	var (
		mu     sync.Mutex
		stored = map[uint16]uint16{}
	)
	srv.OnWrite(func(addr, value uint16) uint16 {
		// The logger keeps the last setpoint (+10 kW) instead of taking the sentinel.
		switch {
		case addr == 40381 && value == 0x7FFF:
			value = 0
		case addr == 40382 && value == 0xFFFF:
			value = 100
		}
		mu.Lock()
		defer mu.Unlock()
		stored[addr] = value

		return value
	})

	out, _, err := runLogger(t, srv, "-power", "10", "-yes")

	if err == nil {
		t.Fatalf("run() error = nil, want the failed restore reported\n%s", out)
	}
	if !strings.Contains(out, "wrote 0 kW instead") {
		t.Errorf("output missing the fallback\n%s", out)
	}
	mu.Lock()
	defer mu.Unlock()
	if got := []uint16{stored[40381], stored[40382]}; !slices.Equal(got, []uint16{0, 0}) {
		t.Errorf("40381 after the run = %04X, want 0 kW", got)
	}
}

// t2Logger rehearses the SmartLogger as T2 (2026-12-18) found it: the first
// write of 40381 moves 41889 and 40737 from 6 to 4 by itself, and in mode 4 it
// answers 0x04 to both 0x7FFFFFFF and 0 kW on 40381. Setting 41889 back to 6
// brings 40737 along and, if clearsSetpoint, leaves 40381 unset again, as the
// UI switch did. refuseSentinel keeps refusing the sentinel and 0 kW in any
// mode; refuseMethod answers 0x04 to every 41889 write.
type t2Logger struct {
	clearsSetpoint bool
	refuseSentinel bool
	refuseMethod   bool
}

func (l t2Logger) install(srv *modbussim.Server) {
	srv.Intercept(func(addr uint16, values []uint16, regs map[uint16]uint16) byte {
		switch addr {
		case 40381:
			restoring := slices.Equal(values, []uint16{0x7FFF, 0xFFFF}) || slices.Equal(values, []uint16{0, 0})
			if restoring && (regs[41889] == huawei.ControlModeRemote || l.refuseSentinel) {
				return 0x04
			}
			if !restoring && regs[41889] != huawei.ControlModeRemote {
				regs[41889], regs[40737] = huawei.ControlModeRemote, huawei.ControlModeRemote
			}
		case 41889:
			if l.refuseMethod {
				return 0x04
			}
			regs[40737] = values[0]
			if l.clearsSetpoint && values[0] == huawei.ControlModeLimitedPower {
				regs[40381], regs[40382] = 0x7FFF, 0xFFFF
			}
		}

		return 0
	})
}

func TestLoggerSwitchesMethodByItself(t *testing.T) {
	srv := newLogger(t)
	t2Logger{clearsSetpoint: true}.install(srv)
	writes := record(srv)

	out, rows, err := runLogger(t, srv, "-power", "10", "-yes")

	if err != nil {
		t.Fatalf("run() error = %v\n%s", err, out)
	}
	got := writes()
	// 41889 back to 6, and no restore of 40381: the switch cleared it.
	if last := got[len(got)-1]; last != (write{41889, huawei.ControlModeLimitedPower}) {
		t.Errorf("last write = %v, want 41889 back to 6", last)
	}
	if slices.Contains(got, write{40381, 0x7FFF}) {
		t.Errorf("sentinel written although 40381 already read unset: %v", got[len(got)-3:])
	}
	for _, s := range []string{"41889 = 4 (remote communication scheduling), the run ends in 6", "read back 41889 = 6, 40737 = 6", "40381 = unset already"} {
		if !strings.Contains(out, s) {
			t.Errorf("output missing %q\n%s", s, out)
		}
	}
	if got := phases(rows); !slices.Equal(got, []string{"write", "after"}) {
		t.Errorf("phases = %v, want [write after]", got)
	}
	if r := rows[1]; r[9] != "41889=4" || r[10] != "40737=4" {
		t.Errorf("first sample = %v, want the logger in mode 4", r)
	}
	if r := rows[len(rows)-1]; r[2] != "after" || r[3] != "40381=unset" || r[9] != "41889=6" || r[10] != "40737=6" {
		t.Errorf("last sample = %v, want 40381 unset and mode 6", r)
	}
}

func TestRefusedSentinelStillRestoresMethod(t *testing.T) {
	srv := newLogger(t)
	t2Logger{refuseSentinel: true}.install(srv)

	out, rows, err := runLogger(t, srv, "-power", "10", "-yes")

	if err == nil || !strings.Contains(err.Error(), "slave node failure") {
		t.Fatalf("run() error = %v, want the 0x04 reported\n%s", err, out)
	}
	for _, s := range []string{"read back 41889 = 6, 40737 = 6", "trying 0 kW", "fallback", "by hand", "RESTORE INCOMPLETE"} {
		if !strings.Contains(out, s) {
			t.Errorf("output missing %q\n%s", s, out)
		}
	}
	if r := rows[len(rows)-1]; r[2] != "after" || r[3] != "40381=10kW" || r[9] != "41889=6" {
		t.Errorf("last sample = %v, want the tail to show 41889 = 6 and the stuck 10 kW", r)
	}
}

func TestRefusedMethodStillRestoresSetpoint(t *testing.T) {
	srv := newLogger(t)
	srv.Set(41889, huawei.ControlModeRemote) // as the logger left it in T2
	srv.Set(40737, huawei.ControlModeRemote)
	srv.Intercept(func(addr uint16, _ []uint16, _ map[uint16]uint16) byte {
		if addr == 41889 {
			return 0x04
		}

		return 0
	})
	writes := record(srv)

	out, _, err := runLogger(t, srv, "-power", "10", "-final-method", "6", "-yes")

	if err == nil || !strings.Contains(err.Error(), "41889") {
		t.Fatalf("run() error = %v, want the failed 41889 restore\n%s", err, out)
	}
	got := writes()
	if tail := got[len(got)-2:]; !slices.Equal(tail, []write{{40381, 0x7FFF}, {40382, 0xFFFF}}) {
		t.Errorf("last write = %v, want the setpoint restored after the failed 41889", tail)
	}
	if !strings.Contains(out, "Active Power Control → Export Limitation") {
		t.Errorf("output missing the hand instruction\n%s", out)
	}
}

func TestFinalMethod(t *testing.T) {
	srv := newLogger(t)
	srv.Set(41889, huawei.ControlModeRemote)
	srv.Set(40737, huawei.ControlModeRemote)
	srv.Intercept(func(addr uint16, values []uint16, regs map[uint16]uint16) byte {
		if addr == 41889 {
			regs[40737] = values[0]
		}

		return 0
	})

	out, _, err := runLogger(t, srv, "-power", "10", "-final-method", "6", "-yes")

	if err != nil {
		t.Fatalf("run() error = %v\n%s", err, out)
	}
	if !strings.Contains(out, "read back 41889 = 6, 40737 = 6") {
		t.Errorf("output missing 41889 = 6 at the end\n%s", out)
	}
}

func TestFinalMethodOutsideAllowlistRefused(t *testing.T) {
	srv := newLogger(t)
	srv.Set(41889, huawei.ControlModeNoLimit)

	_, _, err := runLogger(t, srv, "-power", "10", "-yes")

	if err == nil || !strings.Contains(err.Error(), "-final-method") {
		t.Errorf("run() error = %v, want -final-method asked for", err)
	}
	if n := srv.Writes(); n != 0 {
		t.Errorf("simulator saw %d writes, want 0", n)
	}
}
