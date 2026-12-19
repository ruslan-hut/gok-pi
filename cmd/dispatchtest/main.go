// Command dispatchtest runs the stage 4 dispatch tests of
// doc/huawei-integration.md against a Huawei SmartLogger: it holds an ESS power
// setpoint on 40381, optionally after switching the active power control method
// on 41889, and logs what the plant does once a second.
//
// Only 40381, 41889 and 42256 can be written, always at unit 0. 41889 is
// written only when -method is given, once, at the start. 42256 is written only
// when -final-battery-mode is given, once, at the end (see below). The setpoint
// is capped at ±20 kW
// and rewritten every second until the run ends; the run ends on its own after
// -duration (120 s by default), on Ctrl-C or SIGTERM, or on an error.
// -stop-writes-after stops writing the setpoint part-way while still reading
// every second, to see what the logger's communication timer does with a client
// that only reads (open question 3).
//
// The rollback is in the logger's web UI. dispatchtest never writes 41889 at
// the end of a run: at ELP on 2026-12-18, 1-5 s after it wrote 41889 = 6 to
// end a run, the ESS discharged about 73 kW and the site exported about 95 kW
// for two minutes, until the owner reselected Battery → Maximum
// self-consumption in the web UI. Writing 41889 does not restore the battery
// working mode. On 2026-12-19 a scan of unit 0 found 42256 following the UI's
// battery working mode (2 Maximum self-consumption, 5 TOU); whether writing it
// does what the UI does is not known, and -final-battery-mode 2 tests exactly
// that. 42256 is logged every second in every run. So the end of a run that
// wrote anything is:
//
//  1. the setpoint is no longer written; with -final-battery-mode N, 42256 = N
//     is then written, even if it already reads N (the write is what is under
//     test), and read back. A failure is reported and the restore still runs;
//  2. 40381 is read and, if it was written in the run and differs from its value
//     before the run ("unset" in practice), written back; if that fails, 0 kW
//     (in mode 4 the logger refused both in T2, which is reported);
//  3. the rollback block is printed: what to set in the web UI and what to
//     check after;
//  4. reading and logging go on for -tail (30 s by default, phase "after"),
//     with a WARNING line for every second the ESS discharges more than 20 kW
//     (30014) or the site exports more than 20 kW (32278). A second Ctrl-C ends
//     it;
//  5. 41889, 40737 and 42256 are read once more and the rollback block printed
//     again. The exit status is non-zero if 41889 then differs from its value
//     before the run, if 42256 does not read N with -final-battery-mode N, or
//     if any step failed.
//
// Without -yes it reads the registers, prints the plan and writes nothing.
// -yes also needs -i-know-rollback-is-ui-only. With neither -power nor -method
// it only logs, and needs neither. -final-battery-mode needs -power or -method,
// and the run is refused unless 42256 reads 2 (Maximum self-consumption) before
// it starts.
//
// Usage:
//
//	dispatchtest -addr 10.0.80.91:502                              # log only
//	dispatchtest -addr 10.0.80.91:502 -power 10                    # dry run
//	dispatchtest -addr 10.0.80.91:502 -power 10 -yes -i-know-rollback-is-ui-only   # +10 kW for 120 s
//	dispatchtest -addr 10.0.80.91:502 -power 10 -stop-writes-after 60s -tail 2m -yes -i-know-rollback-is-ui-only
//	dispatchtest -addr 10.0.80.91:502 -power -10 -duration 120s -final-battery-mode 2 -tail 3m -log t4-42256.csv   # dry run of the 42256 test
//	dispatchtest -addr 10.0.80.91:502 -power -10 -duration 120s -final-battery-mode 2 -tail 3m -log t4-42256.csv -yes -i-know-rollback-is-ui-only
package main

import (
	"context"
	"encoding/csv"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"gok-pi/battery/driver/huawei"
	"gok-pi/internal/modbus"
)

const (
	// loggerUnit is the SmartLogger's own unit id, where every writable
	// register lives.
	loggerUnit = 0
	// maxPowerKW caps the setpoint in either direction.
	maxPowerKW = 20
	// maxDuration caps a run, so a forgotten terminal cannot hold a setpoint
	// for long. It caps -tail too.
	maxDuration = 30 * time.Minute
	// restoreTimeout bounds the 40381 restore and the final read of 41889,
	// which run after ctx may have ended.
	restoreTimeout = 20 * time.Second
	// warnKW is the ESS discharge (30014) and grid export (32278) beyond which
	// the tail prints a WARNING line.
	warnKW = 20
	// ackFlag must come with -yes.
	ackFlag = "i-know-rollback-is-ui-only"
	// selfConsumption is the value of 42256 in Battery → Maximum
	// self-consumption, the only mode a run may start from.
	selfConsumption = 2
)

// setpointReg, methodReg and batteryModeReg are the only registers
// dispatchtest writes; modeReg (40737) is read next to methodReg.
var (
	setpointReg = huawei.LoggerESSActivePowerSetpoint
	methodReg   = huawei.LoggerActivePowerControlMethod
	modeReg     = huawei.LoggerActivePowerControlMode
	essFastReg  = huawei.LoggerESSActivePowerFast
	meterReg    = huawei.MeterActivePower
	// batteryModeReg is not in the current logger point table (the old
	// "Working mode" at 42256 was deleted in its issue 45). A scan on
	// 2026-12-19 read 2 in Maximum self-consumption and 5 in TOU, matching
	// Huawei's storage working-mode enum. Writing it is under test.
	batteryModeReg = huawei.Register{Name: "Battery working mode", Addr: 42256, Kind: huawei.U16, Gain: 1, Access: huawei.RW}
)

// methods are the values -method accepts for 41889.
var methods = []uint16{huawei.ControlModeRemote, huawei.ControlModeLimitedPower}

// batteryModes are the values -final-battery-mode accepts for 42256.
var batteryModes = []uint16{selfConsumption}

// writable is the write allowlist: register address to the values it may
// take, nil for any value. Every write goes through checkWrite.
var writable = map[uint16][]uint16{
	setpointReg.Addr:    nil,
	methodReg.Addr:      methods,
	batteryModeReg.Addr: batteryModes,
}

// checkWrite refuses a write outside the allowlist.
func checkWrite(reg huawei.Register, words []uint16) error {
	allowed, ok := writable[reg.Addr]
	if !ok || len(words) != int(reg.Words()) {
		return fmt.Errorf("write %s refused: not on the allowlist", reg)
	}
	if allowed != nil && !slices.Contains(allowed, words[0]) {
		return fmt.Errorf("write %s = %d refused: allowed %v", reg, words[0], allowed)
	}

	return nil
}

func writeReg(ctx context.Context, w *modbus.Writer, reg huawei.Register, words []uint16) error {
	if err := checkWrite(reg, words); err != nil {
		return err
	}

	return w.WriteMultipleRegisters(ctx, loggerUnit, reg.Addr, words)
}

// batteryModeName names the 42256 values seen on site.
func batteryModeName(v uint16) string {
	switch v {
	case 2:
		return "Maximum self-consumption"
	case 5:
		return "TOU"
	}

	return "unknown"
}

// rollback is the instruction printed at the end of every run that wrote
// anything.
const rollback = "Roll back in the web UI now: Active Power Control → Export Limitation, Battery → Maximum self-consumption; " +
	"then check 41889/40737 = 6, 40381 unset, ESS not discharging to grid"

// tick is the setpoint refresh and logging period; tests shorten it.
var tick = time.Second

type probe struct {
	reg  huawei.Register
	unit uint8
}

// main stops the run on the first Ctrl-C or SIGTERM, which leads to the
// restore, and the tail on the second. After that the signals are no longer
// caught, so a third one kills the process.
func main() {
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, os.Interrupt, syscall.SIGTERM)
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	tailCtx, stopTail := context.WithCancel(context.Background())
	defer stopTail()
	go func() {
		<-sigs
		stop()
		<-sigs
		stopTail()
		signal.Stop(sigs)
	}()

	if err := run(ctx, tailCtx, os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "dispatchtest:", err)
		os.Exit(1)
	}
}

type options struct {
	addr      string
	meterUnit uint8
	power     float64
	hasPower  bool
	method    uint16
	finalMode uint16 // 42256 at the end; 0: not written
	duration  time.Duration
	stopAfter time.Duration
	tail      time.Duration
	logPath   string
	timeout   time.Duration
	yes       bool
	ack       bool
}

func (o options) writes() bool { return o.hasPower || o.method != 0 }

func parse(args []string, out io.Writer) (options, error) {
	fs := flag.NewFlagSet("dispatchtest", flag.ContinueOnError)
	fs.SetOutput(out)
	var (
		o         options
		power     = fs.String("power", "", fmt.Sprintf("ESS setpoint for 40381 in kW, |p| ≤ %d; empty: no setpoint", maxPowerKW))
		method    = fs.Uint("method", 0, fmt.Sprintf("value to write to 41889 once at the start, one of %v; 0: leave it. Never written back at the end: roll back in the web UI", methods))
		meterUnit = fs.Uint("meter-unit", 3, "unit id of the grid meter (32278)")
		finalMode = fs.Uint("final-battery-mode", 0, fmt.Sprintf("write 42256 (battery working mode) = N once at the end, one of %v (2 = Maximum self-consumption); "+
			"after the setpoint stops and before the 40381 restore, then read back. Written even if 42256 already reads N: "+
			"the write itself is under test, the web UI rollback stays the fallback. Needs -power or -method; "+
			"the run is refused unless 42256 reads 2 before it. 0: off", batteryModes))
	)
	fs.StringVar(&o.addr, "addr", "", "SmartLogger endpoint as host:port")
	fs.DurationVar(&o.duration, "duration", 120*time.Second, "run length; the restore follows it (max "+maxDuration.String()+")")
	fs.DurationVar(&o.stopAfter, "stop-writes-after", 0, "stop writing the setpoint after this long but keep reading until -duration; 0: write throughout")
	fs.DurationVar(&o.tail, "tail", 30*time.Second, "keep reading and logging this long after the restore (phase \"after\"); 0: stop at once")
	fs.StringVar(&o.logPath, "log", "", "CSV log path (default dispatchtest-<UTC time>.csv)")
	fs.DurationVar(&o.timeout, "timeout", 5*time.Second, "per-request timeout")
	fs.BoolVar(&o.yes, "yes", false, "perform the writes; without it a run with -power or -method is a dry run; needs -"+ackFlag)
	fs.BoolVar(&o.ack, ackFlag, false, "required with -yes: dispatchtest does not restore the battery working mode "+
		"(-final-battery-mode only tests whether a 42256 write does), the rollback is Active Power Control → Export Limitation and Battery → Maximum self-consumption in the web UI, by hand, right after the run")
	if err := fs.Parse(args); err != nil {
		return o, err
	}

	if o.addr == "" {
		return o, errors.New("-addr is required")
	}
	if *meterUnit > 247 {
		return o, fmt.Errorf("-meter-unit %d is not a unit id", *meterUnit)
	}
	o.meterUnit = uint8(*meterUnit)

	if *power != "" {
		p, err := strconv.ParseFloat(*power, 64)
		if err != nil || math.IsNaN(p) || math.IsInf(p, 0) {
			return o, fmt.Errorf("-power %q is not a number", *power)
		}
		if math.Abs(p) > maxPowerKW {
			return o, fmt.Errorf("-power %g kW exceeds ±%d kW", p, maxPowerKW)
		}
		o.power, o.hasPower = p, true
	}

	if *method != 0 {
		if *method > math.MaxUint16 || !slices.Contains(methods, uint16(*method)) {
			return o, fmt.Errorf("-method %d: allowed %v", *method, methods)
		}
		o.method = uint16(*method)
	}
	if *finalMode != 0 {
		if *finalMode > math.MaxUint16 || !slices.Contains(batteryModes, uint16(*finalMode)) {
			return o, fmt.Errorf("-final-battery-mode %d: allowed %v", *finalMode, batteryModes)
		}
		if !o.writes() {
			return o, errors.New("-final-battery-mode needs -power or -method: it ends a run that wrote something")
		}
		o.finalMode = uint16(*finalMode)
	}
	if o.yes && !o.ack {
		return o, fmt.Errorf("-yes needs -%s: dispatchtest does not restore the battery working mode "+
			"(writing 41889 = 6 at the end of a run made the ESS discharge 73 kW at ELP on 2026-12-18); "+
			"be ready to roll back in the web UI right after the run", ackFlag)
	}

	if o.duration < tick || o.duration > maxDuration {
		return o, fmt.Errorf("-duration %s: must be between %s and %s", o.duration, tick, maxDuration)
	}
	if o.stopAfter != 0 {
		if !o.hasPower {
			return o, errors.New("-stop-writes-after needs -power")
		}
		if o.stopAfter < 0 || o.stopAfter >= o.duration {
			return o, fmt.Errorf("-stop-writes-after %s: must be inside -duration %s", o.stopAfter, o.duration)
		}
	}
	if o.tail < 0 || o.tail > maxDuration {
		return o, fmt.Errorf("-tail %s: must be between 0 and %s", o.tail, maxDuration)
	}

	return o, nil
}

// run performs one test. ctx ends the run early, which still restores and
// tails; tailCtx ends the tail early.
func run(ctx, tailCtx context.Context, args []string, out io.Writer) (err error) {
	o, err := parse(args, out)
	if err != nil {
		return err
	}

	probes := []probe{
		{huawei.LoggerESSActivePowerSetpoint, loggerUnit},
		{huawei.LoggerSchedulingTarget, loggerUnit},
		{huawei.LoggerESSActivePower, loggerUnit},
		{huawei.LoggerESSActivePowerFast, loggerUnit},
		{huawei.LoggerSOC, loggerUnit},
		{huawei.MeterActivePower, o.meterUnit},
		{huawei.LoggerActivePowerControlMethod, loggerUnit},
		{huawei.LoggerActivePowerControlMode, loggerUnit},
		{batteryModeReg, loggerUnit},
	}

	c := modbus.New(o.addr, o.timeout)
	defer func() { _ = c.Close() }()

	origSetpoint, err := c.ReadHoldingRegisters(ctx, loggerUnit, setpointReg.Addr, setpointReg.Words())
	if err != nil {
		return fmt.Errorf("read original %s: %w%s", setpointReg, err, hint(err))
	}
	origMethod, err := c.ReadHoldingRegisters(ctx, loggerUnit, methodReg.Addr, methodReg.Words())
	if err != nil {
		return fmt.Errorf("read original %s: %w%s", methodReg, err, hint(err))
	}

	origMode, merr := c.ReadHoldingRegisters(ctx, loggerUnit, batteryModeReg.Addr, batteryModeReg.Words())
	modeText := "err"
	if merr == nil {
		modeText = fmt.Sprintf("%d (%s)", origMode[0], batteryModeName(origMode[0]))
	}

	fmt.Fprintf(out, "before: %s = %s (words %04X), %s = %s (words %04X), %s = %s\n",
		setpointReg, describe(setpointReg, origSetpoint), origSetpoint,
		methodReg, describe(methodReg, origMethod), origMethod,
		batteryModeReg, modeText)
	now, _ := readProbes(ctx, c, probes)
	fmt.Fprintln(out, "now:   ", strings.Join(now, "  "))

	// Only a start from Maximum self-consumption is tested.
	if o.finalMode != 0 {
		switch {
		case merr != nil:
			return fmt.Errorf("refused: read %s: %w%s; -final-battery-mode needs it to read %d before the run", batteryModeReg, merr, hint(merr), selfConsumption)
		case origMode[0] != selfConsumption:
			return fmt.Errorf("refused: %s = %d (%s) before the run, want %d (%s): set Battery → Maximum self-consumption in the web UI first",
				batteryModeReg, origMode[0], batteryModeName(origMode[0]), selfConsumption, batteryModeName(selfConsumption))
		}
	}

	var setpoint []uint16
	if o.hasPower {
		if setpoint, err = setpointReg.Encode(o.power); err != nil {
			return err
		}
	}

	fmt.Fprintln(out, "plan:  ", describePlan(o, origMethod[0]))
	if o.writes() && !o.yes {
		fmt.Fprintln(out, "dry run: nothing written; rerun with -yes")

		return nil
	}

	logPath := o.logPath
	if logPath == "" {
		logPath = "dispatchtest-" + time.Now().UTC().Format("20060102-150405") + ".csv"
	}
	f, err := os.Create(logPath)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	l := &logger{out: out, csv: csv.NewWriter(f), c: c, probes: probes, start: time.Now()}
	header := []string{"time_utc", "elapsed_s", "phase"}
	for _, p := range probes {
		header = append(header, columnName(p.reg))
	}
	if err := l.csv.Write(header); err != nil {
		return err
	}
	fmt.Fprintln(out, "log:   ", logPath)

	if !o.writes() {
		return l.loop(ctx, o, nil)
	}

	w := modbus.NewWriter(c)
	var touchedSetpoint bool
	defer func() {
		rerr := restore(out, c, w, o.finalMode, touchedSetpoint, origSetpoint)
		printRollback(out, o.finalMode)
		terr := l.tail(tailCtx, o.tail)
		merr := checkMethod(out, c, origMethod[0], o.finalMode)
		printRollback(out, o.finalMode)
		if l.warnings > 0 {
			fmt.Fprintf(out, "WARNING: %d samples in the tail above %d kW discharge or export\n", l.warnings, warnKW)
		}
		err = errors.Join(err, rerr, terr, merr)
	}()

	if o.method != 0 {
		if err := writeReg(ctx, w, methodReg, []uint16{o.method}); err != nil {
			return fmt.Errorf("write %s = %d: %w%s", methodReg, o.method, err, hint(err))
		}
		fmt.Fprintf(out, "wrote %s = %d (%s)\n", methodReg, o.method, huawei.ControlModeName(o.method))
	}

	var writeSetpoint func(context.Context) error
	if o.hasPower {
		writeSetpoint = func(ctx context.Context) error {
			touchedSetpoint = true
			if err := writeReg(ctx, w, setpointReg, setpoint); err != nil {
				return fmt.Errorf("write %s = %g kW: %w%s", setpointReg, o.power, err, hint(err))
			}

			return nil
		}
	}

	return l.loop(ctx, o, writeSetpoint)
}

// logger samples the probes into the CSV and onto out.
type logger struct {
	out      io.Writer
	csv      *csv.Writer
	c        *modbus.Client
	probes   []probe
	start    time.Time
	warnings int // tail samples above warnKW discharge or export
}

func (l *logger) sample(ctx context.Context, phase string) error {
	elapsed := time.Since(l.start)
	values, kw := readProbes(ctx, l.c, l.probes)
	row := append([]string{time.Now().UTC().Format("2006-01-02T15:04:05.000Z"), fmt.Sprintf("%.1f", elapsed.Seconds()), phase}, values...)
	if err := l.csv.Write(row); err != nil {
		return err
	}
	l.csv.Flush()
	if err := l.csv.Error(); err != nil {
		return err
	}
	fmt.Fprintf(l.out, "%6.1fs %-7s %s\n", elapsed.Seconds(), phase, strings.Join(values, "  "))

	if phase == "after" {
		if w := warning(kw); w != "" {
			l.warnings++
			fmt.Fprintf(l.out, "WARNING %s: %s; roll back in the web UI now\n", time.Now().UTC().Format("15:04:05Z"), w)
		}
	}

	return nil
}

// warning describes a sample in which the ESS discharges more than warnKW
// (30014 > +warnKW) or the site exports more than warnKW (32278 < -warnKW),
// or returns "".
func warning(kw map[uint16]float64) string {
	var ws []string
	if v, ok := kw[essFastReg.Addr]; ok && v > warnKW {
		ws = append(ws, fmt.Sprintf("ESS discharging %gkW (%d > +%d kW)", v, essFastReg.Addr, warnKW))
	}
	if v, ok := kw[meterReg.Addr]; ok && v < -warnKW {
		ws = append(ws, fmt.Sprintf("exporting %gkW to the grid (%d < -%d kW)", -v, meterReg.Addr, warnKW))
	}

	return strings.Join(ws, ", ")
}

// loop samples every tick until o.duration has passed or ctx ends, writing the
// setpoint first in each tick of the write phase.
func (l *logger) loop(ctx context.Context, o options, writeSetpoint func(context.Context) error) error {
	t := time.NewTicker(tick)
	defer t.Stop()

	for {
		elapsed := time.Since(l.start)
		phase := "read"
		if writeSetpoint != nil {
			phase = "write"
			if o.stopAfter > 0 && elapsed >= o.stopAfter {
				phase = "stopped"
			}
		}
		if phase == "write" {
			if err := writeSetpoint(ctx); err != nil {
				return err
			}
		}

		if err := l.sample(ctx, phase); err != nil {
			return err
		}

		if elapsed+tick > o.duration {
			return nil
		}
		select {
		case <-ctx.Done():
			fmt.Fprintln(l.out, "interrupted")

			return nil
		case <-t.C:
		}
	}
}

// tail goes on sampling, phase "after", for d or until ctx ends.
func (l *logger) tail(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	fmt.Fprintf(l.out, "after: reading for %s more; Ctrl-C to stop\n", d)
	t := time.NewTicker(tick)
	defer t.Stop()
	start := time.Now()

	for {
		if err := l.sample(ctx, "after"); err != nil {
			return err
		}
		if time.Since(start)+tick > d {
			return nil
		}
		select {
		case <-ctx.Done():
			fmt.Fprintln(l.out, "tail stopped")

			return nil
		case <-t.C:
		}
	}
}

// restore writes 42256 = finalMode if set, puts 40381 back as it was before
// the run, if the run wrote it, and reads 41889 and 40737. It never writes
// 41889: see the package comment. A failed 42256 write does not stop the 40381
// restore.
func restore(out io.Writer, c *modbus.Client, w *modbus.Writer, finalMode uint16, touchedSetpoint bool, origSetpoint []uint16) error {
	fmt.Fprintln(out, "end of run: setpoint no longer written")

	ctx, cancel := context.WithTimeout(context.Background(), restoreTimeout)
	defer cancel()
	var berr error
	if finalMode != 0 {
		if berr = writeBatteryMode(ctx, out, c, w, finalMode); berr != nil {
			fmt.Fprintf(out, "FAILED: %v\n", berr)
		}
	}
	var serr error
	if touchedSetpoint {
		serr = restoreSetpoint(ctx, out, c, w, origSetpoint)
	} else {
		// Not written in this run: report it, leave it alone.
		if got, err := c.ReadHoldingRegisters(ctx, loggerUnit, setpointReg.Addr, setpointReg.Words()); err == nil {
			fmt.Fprintf(out, "%s = %s (not written in this run)\n", setpointReg, describe(setpointReg, got))
		}
	}
	if serr != nil {
		fmt.Fprintf(out, "FAILED: %v\n", serr)
	}
	if method, mode, err := readMethod(ctx, c); err == nil {
		fmt.Fprintf(out, "%d = %d, %d = %d (not written back by dispatchtest)\n", methodReg.Addr, method, modeReg.Addr, mode)
	}

	return errors.Join(berr, serr)
}

// writeBatteryMode writes 42256 = v once and reads it back. It writes even if
// 42256 already reads v: whether the write has the UI's effect is the test.
func writeBatteryMode(ctx context.Context, out io.Writer, c *modbus.Client, w *modbus.Writer, v uint16) error {
	if cur, err := c.ReadHoldingRegisters(ctx, loggerUnit, batteryModeReg.Addr, batteryModeReg.Words()); err == nil {
		fmt.Fprintf(out, "%s = %d (%s); writing %d (%s) anyway, the write is under test\n",
			batteryModeReg, cur[0], batteryModeName(cur[0]), v, batteryModeName(v))
	} else {
		fmt.Fprintf(out, "read %s: %v; writing %d anyway\n", batteryModeReg, err, v)
	}
	if err := writeReg(ctx, w, batteryModeReg, []uint16{v}); err != nil {
		return fmt.Errorf("write %s = %d: %w%s", batteryModeReg, v, err, hint(err))
	}
	fmt.Fprintf(out, "wrote %s = %d (%s)\n", batteryModeReg, v, batteryModeName(v))
	got, err := c.ReadHoldingRegisters(ctx, loggerUnit, batteryModeReg.Addr, batteryModeReg.Words())
	if err != nil {
		return fmt.Errorf("read back %s: %w", batteryModeReg, err)
	}
	fmt.Fprintf(out, "read back %s = %d (%s)\n", batteryModeReg, got[0], batteryModeName(got[0]))
	if got[0] != v {
		return fmt.Errorf("%s reads %d after writing %d", batteryModeReg, got[0], v)
	}

	return nil
}

// checkMethod reads 41889, 40737 and 42256 at the very end and fails unless
// 41889 holds its value from before the run and, with finalMode set, 42256
// reads finalMode.
func checkMethod(out io.Writer, c *modbus.Client, orig, finalMode uint16) error {
	ctx, cancel := context.WithTimeout(context.Background(), restoreTimeout)
	defer cancel()
	method, mode, err := readMethod(ctx, c)
	if err != nil {
		return fmt.Errorf("final read of %d and %d: %w", methodReg.Addr, modeReg.Addr, err)
	}
	bm := "err"
	b, berr := c.ReadHoldingRegisters(ctx, loggerUnit, batteryModeReg.Addr, batteryModeReg.Words())
	if berr == nil {
		bm = strconv.Itoa(int(b[0]))
	}
	fmt.Fprintf(out, "final: %d = %d, %d = %d, %d = %s; before the run %d = %d\n",
		methodReg.Addr, method, modeReg.Addr, mode, batteryModeReg.Addr, bm, methodReg.Addr, orig)
	var errs []error
	if method != orig {
		errs = append(errs, fmt.Errorf("%d = %d (%s) at the end, %d before the run: roll back in the web UI",
			methodReg.Addr, method, huawei.ControlModeName(method), orig))
	}
	if finalMode != 0 {
		switch {
		case berr != nil:
			errs = append(errs, fmt.Errorf("final read of %d: %w", batteryModeReg.Addr, berr))
		case b[0] != finalMode:
			errs = append(errs, fmt.Errorf("%d = %d (%s) at the end, wrote %d: roll back in the web UI",
				batteryModeReg.Addr, b[0], batteryModeName(b[0]), finalMode))
		}
	}

	return errors.Join(errs...)
}

func readMethod(ctx context.Context, c *modbus.Client) (method, mode uint16, err error) {
	m, merr := c.ReadHoldingRegisters(ctx, loggerUnit, methodReg.Addr, methodReg.Words())
	p, perr := c.ReadHoldingRegisters(ctx, loggerUnit, modeReg.Addr, modeReg.Words())
	if err := errors.Join(merr, perr); err != nil {
		return 0, 0, err
	}

	return m[0], p[0], nil
}

func printRollback(out io.Writer, finalMode uint16) {
	bar := strings.Repeat("=", 78)
	test := ""
	if finalMode != 0 {
		test = fmt.Sprintf("42256 = %d (%s) was written over Modbus: that write is UNDER TEST, not a known rollback.\n"+
			"Keep the web UI rollback ready and use it the moment the ESS discharges or the site exports.\n",
			finalMode, batteryModeName(finalMode))
	}
	fmt.Fprintf(out, "%s\n%s\n"+
		"dispatchtest does not know a Modbus rollback: writing 41889 is not the UI rollback\n"+
		"(ELP 2026-12-18: 73 kW discharge, 95 kW export after 41889 = 6 was written over Modbus).\n%s%s\n",
		bar, rollback, test, bar)
}

// restoreSetpoint reads 40381 and, unless it already holds orig ("unset" in
// practice), writes orig back and reads it back. If the write fails or the
// read-back differs, for instance because the logger answers 0x04 to the
// sentinel as it did in T2, it writes 0 kW, so that no power order is left
// behind.
func restoreSetpoint(ctx context.Context, out io.Writer, c *modbus.Client, w *modbus.Writer, orig []uint16) error {
	cur, err := c.ReadHoldingRegisters(ctx, loggerUnit, setpointReg.Addr, setpointReg.Words())
	switch {
	case err != nil:
		fmt.Fprintf(out, "read %s: %v; writing %s anyway\n", setpointReg, err, describe(setpointReg, orig))
	case slices.Equal(cur, orig):
		fmt.Fprintf(out, "%s = %s already\n", setpointReg, describe(setpointReg, cur))

		return nil
	}

	err = writeReg(ctx, w, setpointReg, orig)
	if err == nil {
		if err = verify(ctx, out, c, setpointReg, orig); err == nil {
			return nil
		}
	} else {
		err = fmt.Errorf("restore %s to %s: %w%s", setpointReg, describe(setpointReg, orig), err, hint(err))
	}
	fmt.Fprintf(out, "%v; trying 0 kW\n", err)

	zero, _ := setpointReg.Encode(0)
	if zerr := writeReg(ctx, w, setpointReg, zero); zerr != nil {
		return errors.Join(err, fmt.Errorf("fallback %s = 0 kW: %w%s", setpointReg, zerr, hint(zerr)))
	}
	fmt.Fprintf(out, "restore of %s failed, wrote 0 kW instead\n", setpointReg)

	return errors.Join(err, verify(ctx, out, c, setpointReg, zero))
}

func verify(ctx context.Context, out io.Writer, c *modbus.Client, reg huawei.Register, want []uint16) error {
	got, err := c.ReadHoldingRegisters(ctx, loggerUnit, reg.Addr, reg.Words())
	if err != nil {
		return fmt.Errorf("read back %s: %w", reg, err)
	}
	if !slices.Equal(got, want) {
		return fmt.Errorf("%s reads %s after restore, want %s", reg, describe(reg, got), describe(reg, want))
	}
	fmt.Fprintf(out, "restored %s = %s\n", reg, describe(reg, got))

	return nil
}

// readProbes reads every probe once. A failed read shows as "err" so a run
// keeps logging through a transient error. kw holds the decoded value of every
// probe that read and was set, by address.
func readProbes(ctx context.Context, c *modbus.Client, probes []probe) (values []string, kw map[uint16]float64) {
	values = make([]string, len(probes))
	kw = make(map[uint16]float64, len(probes))
	for i, p := range probes {
		words, err := c.ReadHoldingRegisters(ctx, p.unit, p.reg.Addr, p.reg.Words())
		if err != nil {
			values[i] = fmt.Sprintf("%d=err", p.reg.Addr)
			continue
		}
		values[i] = fmt.Sprintf("%d=%s", p.reg.Addr, describe(p.reg, words))
		if raw, err := p.reg.DecodeRaw(words); err == nil && !p.reg.Unset(raw) {
			if v, err := p.reg.Decode(words); err == nil {
				kw[p.reg.Addr] = v
			}
		}
	}

	return values, kw
}

func describe(reg huawei.Register, words []uint16) string {
	raw, err := reg.DecodeRaw(words)
	if err != nil {
		return fmt.Sprintf("%04X", words)
	}
	if reg.Unset(raw) {
		return "unset"
	}
	v, _ := reg.Decode(words)
	if reg.Unit == "" {
		return fmt.Sprintf("%g", v)
	}

	return fmt.Sprintf("%g%s", v, reg.Unit)
}

func columnName(reg huawei.Register) string {
	if reg.Unit == "" {
		return strconv.Itoa(int(reg.Addr))
	}

	return fmt.Sprintf("%d_%s", reg.Addr, reg.Unit)
}

func describePlan(o options, origMethod uint16) string {
	if !o.writes() {
		return fmt.Sprintf("log only for %s, no writes", o.duration)
	}

	var steps []string
	if o.method != 0 {
		steps = append(steps, fmt.Sprintf("%s = %d (%s)", methodReg, o.method, huawei.ControlModeName(o.method)))
	}
	if o.hasPower {
		s := fmt.Sprintf("%s = %g kW every %s", setpointReg, o.power, tick)
		if o.stopAfter > 0 {
			s += fmt.Sprintf(" for %s, then read only", o.stopAfter)
		}
		steps = append(steps, s)
	}
	steps = append(steps, fmt.Sprintf("after %s: setpoint no longer written", o.duration))
	if o.finalMode != 0 {
		steps = append(steps, fmt.Sprintf("%s = %d (%s) written once, even if it already reads %d (the write is under test), and read back",
			batteryModeReg, o.finalMode, batteryModeName(o.finalMode), o.finalMode))
	}
	steps = append(steps, fmt.Sprintf("%s back to its value before the run if written", setpointReg))
	steps = append(steps, fmt.Sprintf("%d and %d read", methodReg.Addr, modeReg.Addr))
	if o.tail > 0 {
		steps = append(steps, fmt.Sprintf("then read for %s more", o.tail))
	}
	if o.finalMode != 0 {
		steps = append(steps, fmt.Sprintf("%d is NOT written back (now %d); the 42256 write is under test: keep the web UI rollback ready", methodReg.Addr, origMethod))
	} else {
		steps = append(steps, fmt.Sprintf("%d is NOT written back (now %d): you roll back in the web UI right after the run", methodReg.Addr, origMethod))
	}

	return strings.Join(steps, "; ")
}

// hint explains the exceptions a write is most likely to meet on this site.
func hint(err error) string {
	var exc modbus.Exception
	if !errors.As(err, &exc) {
		return ""
	}

	switch exc {
	case modbus.ExceptionNoPermission:
		return " (is this host on the logger's Modbus TCP whitelist?)"
	case modbus.ExceptionInvalidFunction:
		return " (the logger does not accept this function code here)"
	case modbus.ExceptionSlaveFailure:
		return " (seen in T2 on 0x7FFFFFFF and 0 kW while 41889 = 4)"
	}

	return ""
}
