package main

import (
	"bytes"
	"context"
	"encoding/csv"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"gok-pi/battery/driver/huawei"
	"gok-pi/internal/modbus/modbussim"
)

const (
	meterUnit = 3
	ack       = "-" + ackFlag
)

func init() {
	tick = 20 * time.Millisecond
}

// methodWrites returns the writes of 41889 in got.
func methodWrites(got []write) []write {
	var ws []write
	for _, w := range got {
		if w.addr == 41889 {
			ws = append(ws, w)
		}
	}

	return ws
}

// wantRollback checks that the rollback block was printed twice: before and
// after the tail.
func wantRollback(t *testing.T, out string) {
	t.Helper()
	if n := strings.Count(out, rollback); n != 2 {
		t.Errorf("rollback block printed %d times, want 2\n%s", n, out)
	}
}

// newLogger seeds a simulator with the logged registers as the Pedernoso logger
// read them: 40381 never set, 41889 and 40737 at 6 (Export Limitation), 42256
// at 2 (Battery → Maximum self-consumption).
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
	srv.Set(42256, 2)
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
	want := []string{"time_utc", "elapsed_s", "phase", "40381_kW", "40738_kW", "40392_kW", "30014_kW", "40515_%", "32278_kW", "41889", "40737", "42256"}
	if !slices.Equal(rows[0], want) {
		t.Errorf("header = %v, want %v", rows[0], want)
	}
	if got := rows[1][3:]; !slices.Equal(got, []string{"40381=unset", "40738=55kW", "40392=0kW", "30014=0kW", "40515=51.2%", "32278=1.5kW", "41889=6", "40737=6", "42256=2"}) {
		t.Errorf("first sample = %v", got)
	}
	if got := phases(rows); !slices.Equal(got, []string{"read"}) {
		t.Errorf("phases = %v, want [read]", got)
	}
}

func TestSetpointIsRefreshedAndRestored(t *testing.T) {
	srv := newLogger(t)
	writes := record(srv)

	out, rows, err := runLogger(t, srv, "-power", "-10", "-yes", ack)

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
	if ws := methodWrites(got); ws != nil {
		t.Errorf("41889 written: %v", ws)
	}
	wantRollback(t, out)
	if got := phases(rows); !slices.Equal(got, []string{"write", "after"}) {
		t.Errorf("phases = %v, want [write after]", got)
	}
	if rows[1][3] != "40381=-10kW" {
		t.Errorf("first sample reads %s, want the setpoint", rows[1][3])
	}
}

func TestMethodWrittenOnlyAtStart(t *testing.T) {
	srv := newLogger(t)
	writes := record(srv)

	out, _, err := runLogger(t, srv, "-method", "4", "-power", "-10", "-yes", ack)

	// 41889 is left at 4, so the run must fail and tell the operator.
	if err == nil || !strings.Contains(err.Error(), "41889 = 4") {
		t.Fatalf("run() error = %v, want 41889 = 4 at the end reported\n%s", err, out)
	}
	got := writes()
	if got[0] != (write{41889, huawei.ControlModeRemote}) {
		t.Errorf("first write = %v, want 41889 = 4", got[0])
	}
	if ws := methodWrites(got); len(ws) != 1 {
		t.Errorf("41889 writes = %v, want only the one at the start", ws)
	}
	if tail := got[len(got)-2:]; !slices.Equal(tail, []write{{40381, 0x7FFF}, {40382, 0xFFFF}}) {
		t.Errorf("last writes = %v, want the setpoint restored", tail)
	}
	wantRollback(t, out)
	if !strings.Contains(out, "final: 41889 = 4, 40737 = 6, 42256 = 2; before the run 41889 = 6") {
		t.Errorf("output missing the final read\n%s", out)
	}
}

func TestStopWritesKeepsReading(t *testing.T) {
	srv := newLogger(t)
	writes := record(srv)

	out, rows, err := runLogger(t, srv, "-power", "10", "-stop-writes-after", "60ms", "-yes", ack)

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
	writes := record(srv)
	ctx, cancel := context.WithTimeout(context.Background(), 70*time.Millisecond)
	defer cancel()
	var out bytes.Buffer
	logPath := filepath.Join(t.TempDir(), "run.csv")

	err := run(ctx, context.Background(), []string{"-addr", srv.Addr(), "-log", logPath, "-power", "10", "-method", "4", "-tail", "60ms", "-yes", ack}, &out)

	if err == nil || !strings.Contains(err.Error(), "41889 = 4") {
		t.Fatalf("run() error = %v, want 41889 = 4 at the end reported\n%s", err, out.String())
	}
	if ws := methodWrites(writes()); !slices.Equal(ws, []write{{41889, huawei.ControlModeRemote}}) {
		t.Errorf("41889 writes = %v, want only the 4 at the start", ws)
	}
	if !strings.Contains(out.String(), "restored ESS active power setpoint (kW)@40381 = unset") {
		t.Errorf("an interrupted run must restore 40381\n%s", out.String())
	}
	if !strings.Contains(out.String(), "after") {
		t.Errorf("an interrupted run must still tail\n%s", out.String())
	}
	wantRollback(t, out.String())
}

func TestDeniedWrite(t *testing.T) {
	srv := newLogger(t)
	srv.DenyWrites(true)

	_, _, err := runLogger(t, srv, "-power", "10", "-yes", ack)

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
		{"final method is gone", []string{"-addr", "x", "-final-method", "6"}, "-final-method"},
		{"battery mode TOU", []string{"-addr", "x", "-power", "1", "-final-battery-mode", "5"}, "allowed [2]"},
		{"battery mode without writes", []string{"-addr", "x", "-final-battery-mode", "2"}, "needs -power or -method"},
		{"yes without the acknowledgement", []string{"-addr", "x", "-power", "10", "-yes"}, ackFlag},
		{"method with yes without the acknowledgement", []string{"-addr", "x", "-method", "4", "-yes"}, ackFlag},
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

	out, _, err := runLogger(t, srv, "-power", "10", "-yes", ack)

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
// answers 0x04 to both 0x7FFFFFFF and 0 kW on 40381.
type t2Logger struct{}

func (t2Logger) install(srv *modbussim.Server) {
	srv.Intercept(func(addr uint16, values []uint16, regs map[uint16]uint16) byte {
		if addr != 40381 {
			return 0
		}
		restoring := slices.Equal(values, []uint16{0x7FFF, 0xFFFF}) || slices.Equal(values, []uint16{0, 0})
		if restoring && regs[41889] == huawei.ControlModeRemote {
			return 0x04
		}
		if !restoring {
			regs[41889], regs[40737] = huawei.ControlModeRemote, huawei.ControlModeRemote
		}

		return 0
	})
}

func TestLoggerSwitchesMethodByItself(t *testing.T) {
	srv := newLogger(t)
	t2Logger{}.install(srv)
	writes := record(srv)

	out, rows, err := runLogger(t, srv, "-power", "10", "-yes", ack)

	// In mode 4 the logger refuses the sentinel and 0 kW, and 41889 stays at
	// 4: both are reported, and 41889 is not touched.
	if err == nil || !strings.Contains(err.Error(), "41889 = 4") || !strings.Contains(err.Error(), "slave node failure") {
		t.Fatalf("run() error = %v, want the refused restore and 41889 = 4 reported\n%s", err, out)
	}
	if ws := methodWrites(writes()); ws != nil {
		t.Errorf("41889 written: %v", ws)
	}
	for _, s := range []string{"trying 0 kW", "41889 = 4, 40737 = 4 (not written back by dispatchtest)", "final: 41889 = 4"} {
		if !strings.Contains(out, s) {
			t.Errorf("output missing %q\n%s", s, out)
		}
	}
	wantRollback(t, out)
	if got := phases(rows); !slices.Equal(got, []string{"write", "after"}) {
		t.Errorf("phases = %v, want [write after]", got)
	}
	if r := rows[1]; r[9] != "41889=4" || r[10] != "40737=4" {
		t.Errorf("first sample = %v, want the logger in mode 4", r)
	}
}

// TestUIRollbackDuringTail rehearses the owner rolling back in the web UI
// while the tail runs: 41889 back at its value before the run clears the exit
// status.
func TestUIRollbackDuringTail(t *testing.T) {
	srv := newLogger(t)
	srv.Intercept(func(addr uint16, values []uint16, regs map[uint16]uint16) byte {
		if addr == 40381 && !slices.Equal(values, []uint16{0x7FFF, 0xFFFF}) {
			regs[41889], regs[40737] = huawei.ControlModeRemote, huawei.ControlModeRemote
		}

		return 0
	})
	go func() {
		time.Sleep(300 * time.Millisecond) // inside the tail: 200 ms run, 400 ms tail
		srv.Set(41889, huawei.ControlModeLimitedPower)
		srv.Set(40737, huawei.ControlModeLimitedPower)
	}()

	out, _, err := runLogger(t, srv, "-power", "10", "-tail", "400ms", "-yes", ack)

	if err != nil {
		t.Fatalf("run() error = %v\n%s", err, out)
	}
	if !strings.Contains(out, "41889 = 4, 40737 = 4 (not written back by dispatchtest)") ||
		!strings.Contains(out, "final: 41889 = 6, 40737 = 6") {
		t.Errorf("output missing mode 4 after the run and 6 at the end\n%s", out)
	}
	wantRollback(t, out)
}

var warningLine = regexp.MustCompile(`(?m)^WARNING \d\d:\d\d:\d\dZ: `)

func TestTailWarnsOnDischargeAndExport(t *testing.T) {
	srv := newLogger(t)
	srv.SetWords(30014, []uint16{0x0001, 0x1D28})                // +73 kW: discharging
	srv.SetUnitWords(meterUnit, 32278, []uint16{0xFFFE, 0x8CE8}) // -95 kW: exporting

	out, rows, err := runLogger(t, srv, "-power", "-10", "-yes", ack)

	if err != nil {
		t.Fatalf("run() error = %v\n%s", err, out)
	}
	var after int
	for _, r := range rows[1:] {
		if r[2] == "after" {
			after++
		}
	}
	// The warning carries a time-only stamp, "WARNING hh:mm:ssZ: ...".
	if n := len(warningLine.FindAllString(out, -1)); n != after || n == 0 {
		t.Errorf("%d WARNING lines, want one per tail sample (%d)\n%s", n, after, out)
	}
	for _, s := range []string{"ESS discharging 73kW (30014 > +20 kW)", "exporting 95kW to the grid (32278 < -20 kW)",
		fmt.Sprintf("WARNING: %d samples in the tail", after)} {
		if !strings.Contains(out, s) {
			t.Errorf("output missing %q\n%s", s, out)
		}
	}
	// Not during the write phase.
	if i, j := strings.Index(out, "WARNING"), strings.Index(out, "after:"); i < j {
		t.Errorf("WARNING before the tail\n%s", out)
	}
}

func TestYesNeedsAcknowledgement(t *testing.T) {
	srv := newLogger(t)

	_, rows, err := runLogger(t, srv, "-power", "10", "-yes")

	if err == nil || !strings.Contains(err.Error(), ackFlag) {
		t.Errorf("run() error = %v, want -%s asked for", err, ackFlag)
	}
	if rows != nil {
		t.Errorf("refused run wrote a log: %v", rows)
	}
	if n := srv.Requests(); n != 0 {
		t.Errorf("simulator saw %d requests, want 0", n)
	}
}

func TestRefusedSentinel(t *testing.T) {
	srv := newLogger(t)
	srv.Intercept(func(addr uint16, values []uint16, _ map[uint16]uint16) byte {
		if addr == 40381 && (slices.Equal(values, []uint16{0x7FFF, 0xFFFF}) || slices.Equal(values, []uint16{0, 0})) {
			return 0x04
		}

		return 0
	})

	out, rows, err := runLogger(t, srv, "-power", "10", "-yes", ack)

	if err == nil || !strings.Contains(err.Error(), "slave node failure") {
		t.Fatalf("run() error = %v, want the 0x04 reported\n%s", err, out)
	}
	for _, s := range []string{"trying 0 kW", "fallback", "FAILED"} {
		if !strings.Contains(out, s) {
			t.Errorf("output missing %q\n%s", s, out)
		}
	}
	wantRollback(t, out)
	if r := rows[len(rows)-1]; r[2] != "after" || r[3] != "40381=10kW" || r[9] != "41889=6" {
		t.Errorf("last sample = %v, want the tail to show the stuck 10 kW", r)
	}
}

// writesOf returns the writes of addr in got.
func writesOf(got []write, addr uint16) []write {
	var ws []write
	for _, w := range got {
		if w.addr == addr {
			ws = append(ws, w)
		}
	}

	return ws
}

func TestFinalBatteryModeWrittenOnceAtTheEnd(t *testing.T) {
	srv := newLogger(t)
	writes := record(srv)

	out, rows, err := runLogger(t, srv, "-power", "-10", "-final-battery-mode", "2", "-yes", ack)

	if err != nil {
		t.Fatalf("run() error = %v\n%s", err, out)
	}
	got := writes()
	if ws := writesOf(got, 42256); !slices.Equal(ws, []write{{42256, 2}}) {
		t.Fatalf("42256 writes = %v, want exactly one of 2", ws)
	}
	i := slices.Index(got, write{42256, 2})
	// Before it only the -10 kW setpoint, after it only the 40381 restore.
	for j := 0; j < i; j += 2 {
		if got[j] != (write{40381, 0xFFFF}) || got[j+1] != (write{40382, 0xFF9C}) {
			t.Fatalf("write %d before 42256 = %v %v, want the -10 kW setpoint", j/2, got[j], got[j+1])
		}
	}
	if i < 2 {
		t.Errorf("42256 written before any setpoint: %v", got)
	}
	if after := got[i+1:]; !slices.Equal(after, []write{{40381, 0x7FFF}, {40382, 0xFFFF}}) {
		t.Errorf("writes after 42256 = %v, want only the 40381 restore", after)
	}
	if ws := methodWrites(got); ws != nil {
		t.Errorf("41889 written: %v", ws)
	}

	// The same order in the output, and the read-back reported.
	order := []string{
		"end of run: setpoint no longer written",
		"Battery working mode@42256 = 2 (Maximum self-consumption); writing 2 (Maximum self-consumption) anyway",
		"wrote Battery working mode@42256 = 2",
		"read back Battery working mode@42256 = 2",
		"restored ESS active power setpoint (kW)@40381 = unset",
		"41889 = 6, 40737 = 6 (not written back by dispatchtest)",
		"after: reading for",
		"final: 41889 = 6, 40737 = 6, 42256 = 2",
	}
	last := -1
	for _, s := range order {
		k := strings.Index(out, s)
		if k < 0 || k < last {
			t.Errorf("output missing %q or out of order\n%s", s, out)
			break
		}
		last = k
	}
	wantRollback(t, out)
	if n := strings.Count(out, "UNDER TEST"); n != 2 {
		t.Errorf("rollback block says the 42256 write is under test %d times, want 2\n%s", n, out)
	}
	if rows[0][len(rows[0])-1] != "42256" {
		t.Errorf("header = %v, want 42256 last", rows[0])
	}
	for _, r := range rows[1:] {
		if r[len(r)-1] != "42256=2" {
			t.Errorf("sample %v, want 42256=2 in every phase", r)
		}
	}
	if got := phases(rows); !slices.Equal(got, []string{"write", "after"}) {
		t.Errorf("phases = %v, want [write after]", got)
	}
}

func TestFinalBatteryModeExceptionStillRestores(t *testing.T) {
	srv := newLogger(t)
	srv.Intercept(func(addr uint16, _ []uint16, _ map[uint16]uint16) byte {
		if addr == 42256 {
			return 0x02
		}

		return 0
	})
	writes := record(srv)

	out, _, err := runLogger(t, srv, "-power", "-10", "-final-battery-mode", "2", "-yes", ack)

	if err == nil || !strings.Contains(err.Error(), "42256") {
		t.Fatalf("run() error = %v, want the refused 42256 write reported\n%s", err, out)
	}
	got := writes()
	if tail := got[len(got)-2:]; !slices.Equal(tail, []write{{40381, 0x7FFF}, {40382, 0xFFFF}}) {
		t.Errorf("last writes = %v, want the 40381 restore after the failed 42256 write", tail)
	}
	for _, s := range []string{"FAILED: write Battery working mode@42256 = 2", "restored ESS active power setpoint (kW)@40381 = unset", "after: reading for"} {
		if !strings.Contains(out, s) {
			t.Errorf("output missing %q\n%s", s, out)
		}
	}
	if ws := methodWrites(got); ws != nil {
		t.Errorf("41889 written: %v", ws)
	}
	wantRollback(t, out)
}

func TestFinalBatteryModeReadBackDiffers(t *testing.T) {
	srv := newLogger(t)
	srv.OnWrite(func(addr, value uint16) uint16 {
		if addr == 42256 {
			return 5 // the logger keeps something else
		}

		return value
	})

	out, _, err := runLogger(t, srv, "-power", "-10", "-final-battery-mode", "2", "-yes", ack)

	if err == nil || !strings.Contains(err.Error(), "reads 5 after writing 2") || !strings.Contains(err.Error(), "42256 = 5 (TOU) at the end") {
		t.Fatalf("run() error = %v, want the read-back and the final 42256 reported\n%s", err, out)
	}
	if !strings.Contains(out, "restored ESS active power setpoint (kW)@40381 = unset") {
		t.Errorf("output missing the 40381 restore\n%s", out)
	}
}

func TestFinalBatteryModeRefusedUnlessSelfConsumption(t *testing.T) {
	for _, tt := range []struct {
		name  string
		setup func(*modbussim.Server)
		want  string
	}{
		{"TOU", func(srv *modbussim.Server) { srv.Set(42256, 5) }, "42256 = 5 (TOU) before the run"},
		{"unreadable", nil, "read Battery working mode@42256"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var srv *modbussim.Server
			if tt.setup != nil {
				srv = newLogger(t)
				tt.setup(srv)
			} else {
				// A logger without 42256: the read answers 0x02.
				var err error
				if srv, err = modbussim.New(map[uint16]uint16{40381: 0x7FFF, 40382: 0xFFFF, 41889: 6, 40737: 6}); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = srv.Close() })
			}

			for _, args := range [][]string{
				{"-power", "-10", "-final-battery-mode", "2", "-yes", ack},
				{"-power", "-10", "-final-battery-mode", "2"}, // the dry run says so too
			} {
				out, rows, err := runLogger(t, srv, args...)
				if err == nil || !strings.Contains(err.Error(), "refused") || !strings.Contains(err.Error(), tt.want) {
					t.Errorf("%v: run() error = %v, want %q\n%s", args, err, tt.want, out)
				}
				if rows != nil {
					t.Errorf("%v: refused run wrote a log", args)
				}
			}
			if n := srv.Writes(); n != 0 {
				t.Errorf("simulator saw %d writes, want 0", n)
			}
		})
	}
}

// TestBatteryModeOnlyCheckedWhenWritten: without -final-battery-mode nothing
// writes 42256, so a run from TOU is not refused.
func TestBatteryModeOnlyCheckedWhenWritten(t *testing.T) {
	srv := newLogger(t)
	srv.Set(42256, 5)
	writes := record(srv)

	out, rows, err := runLogger(t, srv, "-power", "-10", "-yes", ack)

	if err != nil {
		t.Fatalf("run() error = %v\n%s", err, out)
	}
	if ws := writesOf(writes(), 42256); ws != nil {
		t.Errorf("42256 written: %v", ws)
	}
	if r := rows[1]; r[len(r)-1] != "42256=5" {
		t.Errorf("first sample = %v, want 42256=5 logged", r)
	}
	if strings.Contains(out, "UNDER TEST") {
		t.Errorf("rollback block mentions the 42256 test without -final-battery-mode\n%s", out)
	}
}

func TestDryRunShowsBatteryModePlan(t *testing.T) {
	srv := newLogger(t)

	out, _, err := runLogger(t, srv, "-power", "-10", "-final-battery-mode", "2", "-tail", "3m")

	if err != nil {
		t.Fatalf("run() error = %v\n%s", err, out)
	}
	want := "plan:   ESS active power setpoint (kW)@40381 = -10 kW every 20ms; after 200ms: setpoint no longer written; " +
		"Battery working mode@42256 = 2 (Maximum self-consumption) written once, even if it already reads 2 (the write is under test), and read back; " +
		"ESS active power setpoint (kW)@40381 back to its value before the run if written; 41889 and 40737 read; then read for 3m0s more; " +
		"41889 is NOT written back (now 6); the 42256 write is under test: keep the web UI rollback ready"
	if !strings.Contains(out, want) {
		t.Errorf("output missing the plan\nwant %s\n%s", want, out)
	}
	if !strings.Contains(out, "42256 = 2 (Maximum self-consumption)") {
		t.Errorf("output missing 42256 before the run\n%s", out)
	}
	if n := srv.Writes(); n != 0 {
		t.Errorf("simulator saw %d writes, want 0", n)
	}
}

func TestCheckWriteAllowlist(t *testing.T) {
	if err := checkWrite(batteryModeReg, []uint16{5}); err == nil {
		t.Error("42256 = 5 allowed")
	}
	if err := checkWrite(methodReg, []uint16{2}); err == nil {
		t.Error("41889 = 2 allowed")
	}
	if err := checkWrite(huawei.LoggerCommTimeout, []uint16{300}); err == nil {
		t.Error("41948 allowed")
	}
	if err := checkWrite(batteryModeReg, []uint16{2}); err != nil {
		t.Errorf("42256 = 2 refused: %v", err)
	}
}
