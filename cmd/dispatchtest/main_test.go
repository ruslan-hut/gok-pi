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

func init() { tick = 20 * time.Millisecond }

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
	args := append([]string{"-addr", srv.Addr(), "-log", logPath, "-duration", "200ms"}, extra...)
	var out bytes.Buffer

	err := run(context.Background(), args, &out)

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
	if got := phases(rows); !slices.Equal(got, []string{"write"}) {
		t.Errorf("phases = %v, want [write]", got)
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
	if last := got[len(got)-1]; last != (write{41889, huawei.ControlModeLimitedPower}) {
		t.Errorf("last write = %v, want 41889 back to 6", last)
	}
	if restoreSetpoint := got[len(got)-3 : len(got)-1]; !slices.Equal(restoreSetpoint, []write{{40381, 0x7FFF}, {40382, 0xFFFF}}) {
		t.Errorf("setpoint restore = %v, want it before 41889", restoreSetpoint)
	}
}

func TestStopWritesKeepsReading(t *testing.T) {
	srv := newLogger(t)
	writes := record(srv)

	out, rows, err := runLogger(t, srv, "-power", "10", "-stop-writes-after", "60ms", "-yes")

	if err != nil {
		t.Fatalf("run() error = %v\n%s", err, out)
	}
	if got := phases(rows); !slices.Equal(got, []string{"write", "stopped"}) {
		t.Errorf("phases = %v, want [write stopped]", got)
	}
	var stopped int
	for _, r := range rows[1:] {
		if r[2] == "stopped" {
			stopped++
		}
	}
	// Two words per setpoint write, plus the two-word restore.
	if n, want := len(writes())/2-1, len(rows)-1-stopped; n != want {
		t.Errorf("setpoint written %d times, want %d: one per write-phase sample", n, want)
	}
}

func TestInterruptRestores(t *testing.T) {
	srv := newLogger(t)
	ctx, cancel := context.WithTimeout(context.Background(), 70*time.Millisecond)
	defer cancel()
	var out bytes.Buffer

	err := run(ctx, []string{"-addr", srv.Addr(), "-log", filepath.Join(t.TempDir(), "run.csv"), "-power", "10", "-method", "4", "-yes"}, &out)

	if err != nil && !strings.Contains(err.Error(), "context deadline exceeded") {
		t.Fatalf("run() error = %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "restored Active power control method@41889 = 6") ||
		!strings.Contains(out.String(), "restored ESS active power setpoint (kW)@40381 = unset") {
		t.Errorf("an interrupted run must restore both registers\n%s", out.String())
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
