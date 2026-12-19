package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"gok-pi/battery/driver/huawei"
	"gok-pi/internal/modbus"
	"gok-pi/internal/modbus/modbussim"
)

var scanClock = func() time.Time { return time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC) }

func newScanSim(t *testing.T, regs map[uint16]uint16) *modbussim.Server {
	t.Helper()

	srv, err := modbussim.New(regs)
	if err != nil {
		t.Fatalf("start simulator: %v", err)
	}
	t.Cleanup(func() { _ = srv.Close() })

	return srv
}

func scanReader(srv *modbussim.Server, timeout time.Duration, retries int) *reader {
	return &reader{client: modbus.New(srv.Addr(), timeout), retries: retries}
}

// valueLines returns the non-comment lines of a scan.
func valueLines(s string) []string {
	var out []string
	for _, l := range strings.Split(strings.TrimRight(s, "\n"), "\n") {
		if l != "" && !strings.HasPrefix(l, "#") {
			out = append(out, l)
		}
	}

	return out
}

func TestScanBisectsRefusedBlocks(t *testing.T) {
	// 100..163 implemented except 110 and 140..149; nothing above 163. Every
	// first block of 64 is refused as a whole, as a real device does.
	regs := map[uint16]uint16{}
	for a := uint16(100); a <= 163; a++ {
		if a == 110 || (a >= 140 && a <= 149) {
			continue
		}
		regs[a] = a * 3
	}
	srv := newScanSim(t, regs)

	var out bytes.Buffer
	err := scanRange(context.Background(), scanReader(srv, time.Second, 0), &out, scanOptions{
		from: 100, to: 199, block: 64, device: "ess", now: scanClock,
	})
	if err != nil {
		t.Fatalf("scanRange() error = %v", err)
	}

	got := out.String()
	if n := len(valueLines(got)); n != len(regs) {
		t.Errorf("scan found %d registers, want %d\n%s", n, len(regs), got)
	}
	for _, want := range []string{
		"# unreadable 110 0x02 invalid address\n",
		"# unreadable 140-149 0x02 invalid address\n",
		"# unreadable 164-199 0x02 invalid address\n",
		"# readable 53 unreadable 47 in 3 ranges",
		"163\t0x01E9\t489\t489\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("scan output missing %q\n%s", want, got)
		}
	}
	if strings.Contains(got, "\n110\t") || strings.Contains(got, "\n145\t") {
		t.Errorf("scan printed a refused register\n%s", got)
	}
	if srv.Writes() != 0 {
		t.Errorf("scan sent %d write requests, want 0", srv.Writes())
	}
}

func TestScanOutputFormat(t *testing.T) {
	srv := newScanSim(t, map[uint16]uint16{
		40002: 0xFFFF, 40000: 6, 40001: 0x8000, 40004: 1,
	})

	var out bytes.Buffer
	r := scanReader(srv, time.Second, 0)
	r.unit = 0
	err := scanRange(context.Background(), r, &out, scanOptions{
		from: 40000, to: 40004, block: 64, pause: time.Millisecond, device: "logger", now: scanClock,
	})
	if err != nil {
		t.Fatalf("scanRange() error = %v", err)
	}

	want := "# essprobe scan, read-only (0x03)\n" +
		"# endpoint " + srv.Addr() + " unit 0 device logger\n" +
		"# range 40000-40004 block 64 pause 1ms\n" +
		"# started 2026-12-19T10:00:00Z finished 2026-12-19T10:00:00Z\n" +
		"# readable 4 unreadable 1 in 1 ranges, requests 6\n" +
		"# unreadable 40003 0x02 invalid address\n" +
		"40000\t0x0006\t6\t6\n" +
		"40001\t0x8000\t32768\t-32768\n" +
		"40002\t0xFFFF\t65535\t-1\n" +
		"40004\t0x0001\t1\t1\n"
	if got := out.String(); got != want {
		t.Errorf("scan output =\n%s\nwant\n%s", got, want)
	}

	// The same device scanned twice gives the same output.
	var again bytes.Buffer
	if err := scanRange(context.Background(), r, &again, scanOptions{
		from: 40000, to: 40004, block: 64, pause: time.Millisecond, device: "logger", now: scanClock,
	}); err != nil {
		t.Fatalf("second scanRange() error = %v", err)
	}
	if again.String() != out.String() {
		t.Errorf("two scans of an unchanged device differ:\n%s\n---\n%s", out.String(), again.String())
	}
}

func TestScanBlockBoundaries(t *testing.T) {
	regs := map[uint16]uint16{}
	for a := uint16(0); a <= 20; a++ {
		regs[a] = a
	}
	srv := newScanSim(t, regs)

	var out bytes.Buffer
	if err := scanRange(context.Background(), scanReader(srv, time.Second, 0), &out, scanOptions{
		from: 3, to: 17, block: 4, device: "ess", now: scanClock,
	}); err != nil {
		t.Fatalf("scanRange() error = %v", err)
	}

	lines := valueLines(out.String())
	if len(lines) != 15 || !strings.HasPrefix(lines[0], "3\t") || !strings.HasPrefix(lines[14], "17\t") {
		t.Errorf("scan 3-17 lines = %q", lines)
	}
	if !strings.Contains(out.String(), "requests 4\n") {
		t.Errorf("scan of 15 registers in blocks of 4 did not take 4 requests\n%s", out.String())
	}
}

func TestScanRetriesBusy(t *testing.T) {
	regs := map[uint16]uint16{}
	for a := uint16(0); a < 200; a++ {
		regs[a] = a
	}
	srv := newScanSim(t, regs)
	srv.FailEvery(3)

	var out bytes.Buffer
	if err := scanRange(context.Background(), scanReader(srv, time.Second, 2), &out, scanOptions{
		from: 0, to: 199, block: 16, device: "ess", now: scanClock,
	}); err != nil {
		t.Fatalf("scanRange() error = %v", err)
	}
	if n := len(valueLines(out.String())); n != 200 {
		t.Errorf("scan with busy answers found %d registers, want 200\n%s", n, out.String())
	}
}

func TestScanAbortsWhenNothingAnswers(t *testing.T) {
	srv := newScanSim(t, map[uint16]uint16{0: 1})
	srv.SetUnit(9) // unit 0 is not behind this gateway: no answer at all

	var out bytes.Buffer
	err := scanRange(context.Background(), scanReader(srv, 100*time.Millisecond, 0), &out, scanOptions{
		from: 0, to: 9999, block: 64, device: "ess", now: scanClock,
	})
	if err == nil {
		t.Fatal("scanRange() succeeded against a silent endpoint")
	}
	got := out.String()
	if !strings.Contains(got, "# INCOMPLETE:") || !strings.Contains(got, "requests 3\n") {
		t.Errorf("aborted scan output\n%s", got)
	}
	if !strings.Contains(got, "# unreadable 0-191 no answer\n") {
		t.Errorf("aborted scan does not list the unanswered span\n%s", got)
	}
}

func TestScanSkipsKnownMeasurements(t *testing.T) {
	skip := knownMeasurements(loggerDevice)
	if !skip[huawei.LoggerSOC.Addr] {
		t.Fatalf("logger SOC %d is not a known measurement", huawei.LoggerSOC.Addr)
	}
	if w := huawei.LoggerActivePowerSetpoint; skip[w.Addr] {
		t.Fatalf("writable register %d treated as a measurement", w.Addr)
	}

	soc := huawei.LoggerSOC.Addr
	srv := newScanSim(t, map[uint16]uint16{soc - 1: 7, soc: 923, soc + 1: 8})

	var out bytes.Buffer
	if err := scanRange(context.Background(), scanReader(srv, time.Second, 0), &out, scanOptions{
		from: soc - 1, to: soc + 1, block: 64, device: "logger", now: scanClock,
		skip: skip, skipNote: "test",
	}); err != nil {
		t.Fatalf("scanRange() error = %v", err)
	}

	got := out.String()
	want := 0
	for _, a := range []uint16{soc - 1, soc, soc + 1} {
		printed := strings.Contains(got, "\n"+strconv.Itoa(int(a))+"\t")
		if skip[a] {
			want++
		}
		if printed == skip[a] {
			t.Errorf("register %d: printed = %v, known measurement = %v\n%s", a, printed, skip[a], got)
		}
	}
	if !strings.Contains(got, "# skipped "+strconv.Itoa(want)+" readable registers: test\n") {
		t.Errorf("scan header does not report %d skipped registers\n%s", want, got)
	}
}

// TestEssprobeCannotWrite guards the property the package comment promises:
// no non-test file of essprobe constructs a Modbus writer.
func TestEssprobeCannotWrite(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(b, []byte("modbus.NewWriter")) || bytes.Contains(b, []byte("modbus.Writer")) {
			t.Errorf("%s uses the Modbus writer", f)
		}
	}
}
