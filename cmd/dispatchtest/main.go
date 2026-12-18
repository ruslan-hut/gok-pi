// Command dispatchtest runs the stage 4 dispatch tests of
// doc/huawei-integration.md against a Huawei SmartLogger: it holds an ESS power
// setpoint on 40381, optionally after switching the active power control method
// on 41889, and logs what the plant does once a second.
//
// Only 40381 and 41889 can be written, always at unit 0. The setpoint is capped
// at ±20 kW and rewritten every second until the run ends; the run ends on its
// own after -duration (120 s by default), on Ctrl-C or SIGTERM, or on an error.
// -stop-writes-after stops writing the setpoint part-way while still reading
// every second, to see what the logger's communication timer does with a client
// that only reads (open question 3).
//
// The logger switches 41889 and 40737 to 4 by itself on the first write of
// 40381 (T2, 2026-12-18), so the end of a run that wrote anything does not
// depend on what dispatchtest wrote:
//
//  1. the setpoint is no longer written;
//  2. 41889 is set to -final-method (default: the value it read before the run)
//     if it reads anything else, and 41889 and 40737 are read back;
//  3. 40381 is read and, if it was written in the run and differs from its value
//     before the run ("unset" in practice), written back; if that fails, 0 kW;
//  4. reading and logging go on for -tail (30 s by default, phase "after"), to
//     see whether the ESS returns to self-consumption. A second Ctrl-C ends it.
//
// A failure in step 2 does not skip step 3. Every failure is printed with what to
// set by hand in the logger's web UI, and the exit status is non-zero.
//
// Without -yes it reads the registers, prints the plan and writes nothing.
// With neither -power nor -method it only logs, and needs no -yes.
//
// Usage:
//
//	dispatchtest -addr 10.0.80.91:502                              # log only
//	dispatchtest -addr 10.0.80.91:502 -power 10                    # dry run
//	dispatchtest -addr 10.0.80.91:502 -power 10 -yes               # T2: +10 kW for 120 s, back to the 41889 read before
//	dispatchtest -addr 10.0.80.91:502 -power 10 -stop-writes-after 60s -yes   # T3
//	dispatchtest -addr 10.0.80.91:502 -method 4 -power -10 -yes    # T4
//	dispatchtest -addr 10.0.80.91:502 -power 10 -final-method 6 -tail 2m -yes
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
	// loggerUnit is the SmartLogger's own unit id, where both writable
	// registers live.
	loggerUnit = 0
	// maxPowerKW caps the setpoint in either direction.
	maxPowerKW = 20
	// maxDuration caps a run, so a forgotten terminal cannot hold a setpoint
	// for long. It caps -tail too.
	maxDuration = 30 * time.Minute
	// restoreTimeout bounds each step of the restore, which runs after ctx may
	// have ended; the 41889 and the 40381 step get one each, so a hang in the
	// first does not starve the second.
	restoreTimeout = 20 * time.Second
)

// setpointReg and methodReg are the only registers dispatchtest writes;
// modeReg (40737) is read back next to methodReg.
var (
	setpointReg = huawei.LoggerESSActivePowerSetpoint
	methodReg   = huawei.LoggerActivePowerControlMethod
	modeReg     = huawei.LoggerActivePowerControlMode
)

// methods are the values -method and -final-method accept for 41889, and the
// only ones the restore writes.
var methods = []uint16{huawei.ControlModeRemote, huawei.ControlModeLimitedPower}

// uiNames are the names the logger's web UI gives the methods, for the
// "set it by hand" messages.
var uiNames = map[uint16]string{
	huawei.ControlModeRemote:       "Remote communication scheduling",
	huawei.ControlModeLimitedPower: "Export Limitation",
}

var (
	// tick is the setpoint refresh and logging period; tests shorten it.
	tick = time.Second
	// settle is how long the restore waits for 41889 and 40737 to read the
	// final method; tests shorten it.
	settle = 5 * time.Second
)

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
	addr        string
	meterUnit   uint8
	power       float64
	hasPower    bool
	method      uint16
	finalMethod uint16
	duration    time.Duration
	stopAfter   time.Duration
	tail        time.Duration
	logPath     string
	timeout     time.Duration
	yes         bool
}

func (o options) writes() bool { return o.hasPower || o.method != 0 }

func parse(args []string, out io.Writer) (options, error) {
	fs := flag.NewFlagSet("dispatchtest", flag.ContinueOnError)
	fs.SetOutput(out)
	var (
		o           options
		power       = fs.String("power", "", fmt.Sprintf("ESS setpoint for 40381 in kW, |p| ≤ %d; empty: no setpoint", maxPowerKW))
		method      = fs.Uint("method", 0, fmt.Sprintf("value to write to 41889 for the run, one of %v; 0: leave it", methods))
		finalMethod = fs.Uint("final-method", 0, fmt.Sprintf("value 41889 must hold when the run ends, one of %v; 0: the value read before the run", methods))
		meterUnit   = fs.Uint("meter-unit", 3, "unit id of the grid meter (32278)")
	)
	fs.StringVar(&o.addr, "addr", "", "SmartLogger endpoint as host:port")
	fs.DurationVar(&o.duration, "duration", 120*time.Second, "run length; the restore follows it (max "+maxDuration.String()+")")
	fs.DurationVar(&o.stopAfter, "stop-writes-after", 0, "stop writing the setpoint after this long but keep reading until -duration; 0: write throughout")
	fs.DurationVar(&o.tail, "tail", 30*time.Second, "keep reading and logging this long after the restore (phase \"after\"); 0: stop at once")
	fs.StringVar(&o.logPath, "log", "", "CSV log path (default dispatchtest-<UTC time>.csv)")
	fs.DurationVar(&o.timeout, "timeout", 5*time.Second, "per-request timeout")
	fs.BoolVar(&o.yes, "yes", false, "perform the writes; without it a run with -power or -method is a dry run")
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
	if *finalMethod != 0 {
		if *finalMethod > math.MaxUint16 || !slices.Contains(methods, uint16(*finalMethod)) {
			return o, fmt.Errorf("-final-method %d: allowed %v", *finalMethod, methods)
		}
		o.finalMethod = uint16(*finalMethod)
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

	fmt.Fprintf(out, "before: %s = %s (words %04X), %s = %s (words %04X)\n",
		setpointReg, describe(setpointReg, origSetpoint), origSetpoint,
		methodReg, describe(methodReg, origMethod), origMethod)
	fmt.Fprintln(out, "now:   ", strings.Join(sample(ctx, c, probes), "  "))

	if o.finalMethod == 0 {
		o.finalMethod = origMethod[0]
	}
	if o.writes() && !slices.Contains(methods, o.finalMethod) {
		return fmt.Errorf("%s reads %d before the run, which the restore may not write (allowed %v); pass -final-method", methodReg, origMethod[0], methods)
	}

	var setpoint []uint16
	if o.hasPower {
		if setpoint, err = setpointReg.Encode(o.power); err != nil {
			return err
		}
	}

	fmt.Fprintln(out, "plan:  ", describePlan(o))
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
		rerr := restore(out, c, w, o.finalMethod, touchedSetpoint, origSetpoint)
		if rerr != nil {
			fmt.Fprintf(out, "RESTORE INCOMPLETE. Set the plant back by hand in the SmartLogger web UI: "+
				"Active Power Control → %s, Battery → Maximum self-consumption; then check that %d reads %d, %d reads %d and %d reads unset.\n",
				uiName(o.finalMethod), methodReg.Addr, o.finalMethod, modeReg.Addr, o.finalMethod, setpointReg.Addr)
		}
		err = errors.Join(err, rerr, l.tail(tailCtx, o.tail))
	}()

	if o.method != 0 {
		if err := w.WriteMultipleRegisters(ctx, loggerUnit, methodReg.Addr, []uint16{o.method}); err != nil {
			return fmt.Errorf("write %s = %d: %w%s", methodReg, o.method, err, hint(err))
		}
		fmt.Fprintf(out, "wrote %s = %d (%s)\n", methodReg, o.method, huawei.ControlModeName(o.method))
	}

	var writeSetpoint func(context.Context) error
	if o.hasPower {
		writeSetpoint = func(ctx context.Context) error {
			touchedSetpoint = true
			if err := w.WriteMultipleRegisters(ctx, loggerUnit, setpointReg.Addr, setpoint); err != nil {
				return fmt.Errorf("write %s = %g kW: %w%s", setpointReg, o.power, err, hint(err))
			}

			return nil
		}
	}

	return l.loop(ctx, o, writeSetpoint)
}

// logger samples the probes into the CSV and onto out.
type logger struct {
	out    io.Writer
	csv    *csv.Writer
	c      *modbus.Client
	probes []probe
	start  time.Time
}

func (l *logger) sample(ctx context.Context, phase string) error {
	elapsed := time.Since(l.start)
	values := sample(ctx, l.c, l.probes)
	row := append([]string{time.Now().UTC().Format("2006-01-02T15:04:05.000Z"), fmt.Sprintf("%.1f", elapsed.Seconds()), phase}, values...)
	if err := l.csv.Write(row); err != nil {
		return err
	}
	l.csv.Flush()
	if err := l.csv.Error(); err != nil {
		return err
	}
	fmt.Fprintf(l.out, "%6.1fs %-7s %s\n", elapsed.Seconds(), phase, strings.Join(values, "  "))

	return nil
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

// restore leaves the plant in finalMethod and the setpoint as it was before the
// run. 41889 comes first, since the logger moved it to 4 by itself and the
// setpoint may not be restorable until it is back. Each step has its own
// timeout, and a failure in the first does not skip the second.
func restore(out io.Writer, c *modbus.Client, w *modbus.Writer, finalMethod uint16, touchedSetpoint bool, origSetpoint []uint16) error {
	fmt.Fprintln(out, "restore:")

	ctx, cancel := context.WithTimeout(context.Background(), restoreTimeout)
	merr := restoreMethod(ctx, out, c, w, finalMethod)
	cancel()
	if merr != nil {
		fmt.Fprintf(out, "FAILED: %v\n  set it by hand in the web UI: Active Power Control → %s\n", merr, uiName(finalMethod))
	}

	ctx, cancel = context.WithTimeout(context.Background(), restoreTimeout)
	defer cancel()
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
		fmt.Fprintf(out, "FAILED: %v\n  set it by hand in the web UI: Battery → Maximum self-consumption, Active Power Control → %s\n", serr, uiName(finalMethod))
	}

	return errors.Join(merr, serr)
}

// restoreMethod writes final to 41889 unless it already reads so, then waits
// up to settle for 41889 and 40737 both to read it.
func restoreMethod(ctx context.Context, out io.Writer, c *modbus.Client, w *modbus.Writer, final uint16) error {
	cur, err := c.ReadHoldingRegisters(ctx, loggerUnit, methodReg.Addr, methodReg.Words())
	switch {
	case err != nil:
		fmt.Fprintf(out, "read %s: %v; writing %d anyway\n", methodReg, err, final)
	case cur[0] == final:
		fmt.Fprintf(out, "%s = %d (%s) already\n", methodReg, final, huawei.ControlModeName(final))
	default:
		fmt.Fprintf(out, "%s = %d (%s), the run ends in %d\n", methodReg, cur[0], huawei.ControlModeName(cur[0]), final)
	}
	if err != nil || cur[0] != final {
		if err := w.WriteMultipleRegisters(ctx, loggerUnit, methodReg.Addr, []uint16{final}); err != nil {
			return fmt.Errorf("write %s = %d: %w%s", methodReg, final, err, hint(err))
		}
		fmt.Fprintf(out, "wrote %s = %d (%s)\n", methodReg, final, huawei.ControlModeName(final))
	}

	deadline := time.Now().Add(settle)
	for {
		method, merr := c.ReadHoldingRegisters(ctx, loggerUnit, methodReg.Addr, methodReg.Words())
		mode, perr := c.ReadHoldingRegisters(ctx, loggerUnit, modeReg.Addr, modeReg.Words())
		ok := merr == nil && perr == nil && method[0] == final && mode[0] == final
		if ok || time.Now().After(deadline) || ctx.Err() != nil {
			if err := errors.Join(merr, perr); err != nil {
				return fmt.Errorf("read back %d and %d: %w", methodReg.Addr, modeReg.Addr, err)
			}
			fmt.Fprintf(out, "read back %d = %d, %d = %d\n", methodReg.Addr, method[0], modeReg.Addr, mode[0])
			if !ok {
				return fmt.Errorf("%d = %d and %d = %d after the restore, want %d (%s)", methodReg.Addr, method[0], modeReg.Addr, mode[0], final, huawei.ControlModeName(final))
			}

			return nil
		}
		select {
		case <-ctx.Done():
		case <-time.After(tick):
		}
	}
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

	err = w.WriteMultipleRegisters(ctx, loggerUnit, setpointReg.Addr, orig)
	if err == nil {
		if err = verify(ctx, out, c, setpointReg, orig); err == nil {
			return nil
		}
	} else {
		err = fmt.Errorf("restore %s to %s: %w%s", setpointReg, describe(setpointReg, orig), err, hint(err))
	}
	fmt.Fprintf(out, "%v; trying 0 kW\n", err)

	zero, _ := setpointReg.Encode(0)
	if zerr := w.WriteMultipleRegisters(ctx, loggerUnit, setpointReg.Addr, zero); zerr != nil {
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

func uiName(method uint16) string {
	if s, ok := uiNames[method]; ok {
		return s
	}

	return huawei.ControlModeName(method)
}

// sample reads every probe once. A failed read shows as "err" so a run keeps
// logging through a transient error.
func sample(ctx context.Context, c *modbus.Client, probes []probe) []string {
	values := make([]string, len(probes))
	for i, p := range probes {
		words, err := c.ReadHoldingRegisters(ctx, p.unit, p.reg.Addr, p.reg.Words())
		if err != nil {
			values[i] = fmt.Sprintf("%d=err", p.reg.Addr)
			continue
		}
		values[i] = fmt.Sprintf("%d=%s", p.reg.Addr, describe(p.reg, words))
	}

	return values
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

func describePlan(o options) string {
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
	steps = append(steps, fmt.Sprintf("after %s: %s = %d (%s), then %s back to its value before the run if written", o.duration,
		methodReg, o.finalMethod, huawei.ControlModeName(o.finalMethod), setpointReg))
	if o.tail > 0 {
		steps = append(steps, fmt.Sprintf("then read for %s more", o.tail))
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
