// Command dispatchtest runs the stage 4 dispatch tests of
// doc/huawei-integration.md against a Huawei SmartLogger: it holds an ESS power
// setpoint on 40381, optionally after switching the active power control method
// on 41889, and logs what the plant does once a second.
//
// Only 40381 and 41889 can be written, always at unit 0. The setpoint is capped
// at ±20 kW and rewritten every second until the run ends; the run ends on its
// own after -duration (120 s by default) or on Ctrl-C, and then the words both
// registers held before the run are written back, 0x7FFFFFFF ("not set")
// included. -stop-writes-after stops writing the setpoint part-way while still
// reading every second, to see what the logger's communication timer does with
// a client that only reads (open question 3).
//
// Without -yes it reads the registers, prints the plan and writes nothing.
// With neither -power nor -method it only logs, and needs no -yes.
//
// Usage:
//
//	dispatchtest -addr 10.0.80.91:502                              # log only
//	dispatchtest -addr 10.0.80.91:502 -power 10                    # dry run
//	dispatchtest -addr 10.0.80.91:502 -power 10 -yes               # T2: +10 kW for 120 s
//	dispatchtest -addr 10.0.80.91:502 -power 10 -stop-writes-after 60s -yes   # T3
//	dispatchtest -addr 10.0.80.91:502 -method 4 -power -10 -yes    # T4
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
	// for long.
	maxDuration = 30 * time.Minute
	// restoreTimeout bounds the restore, which runs after ctx may have ended.
	restoreTimeout = 15 * time.Second
)

// setpointReg and methodReg are the only registers dispatchtest writes.
var (
	setpointReg = huawei.LoggerESSActivePowerSetpoint
	methodReg   = huawei.LoggerActivePowerControlMethod
)

// methods are the values -method accepts for 41889.
var methods = []uint16{huawei.ControlModeRemote, huawei.ControlModeLimitedPower}

// tick is the setpoint refresh and logging period; tests shorten it.
var tick = time.Second

type probe struct {
	reg  huawei.Register
	unit uint8
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := run(ctx, os.Args[1:], os.Stdout); err != nil {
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
	duration  time.Duration
	stopAfter time.Duration
	logPath   string
	timeout   time.Duration
	yes       bool
}

func (o options) writes() bool { return o.hasPower || o.method != 0 }

func parse(args []string, out io.Writer) (options, error) {
	fs := flag.NewFlagSet("dispatchtest", flag.ContinueOnError)
	fs.SetOutput(out)
	var (
		o         options
		power     = fs.String("power", "", fmt.Sprintf("ESS setpoint for 40381 in kW, |p| ≤ %d; empty: no setpoint", maxPowerKW))
		method    = fs.Uint("method", 0, fmt.Sprintf("value to write to 41889 for the run, one of %v; 0: leave it", methods))
		meterUnit = fs.Uint("meter-unit", 3, "unit id of the grid meter (32278)")
	)
	fs.StringVar(&o.addr, "addr", "", "SmartLogger endpoint as host:port")
	fs.DurationVar(&o.duration, "duration", 120*time.Second, "run length; the originals are restored after it (max "+maxDuration.String()+")")
	fs.DurationVar(&o.stopAfter, "stop-writes-after", 0, "stop writing the setpoint after this long but keep reading until -duration; 0: write throughout")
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

	return o, nil
}

func run(ctx context.Context, args []string, out io.Writer) (err error) {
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
	log := csv.NewWriter(f)
	header := []string{"time_utc", "elapsed_s", "phase"}
	for _, p := range probes {
		header = append(header, columnName(p.reg))
	}
	if err := log.Write(header); err != nil {
		return err
	}
	fmt.Fprintln(out, "log:   ", logPath)

	if !o.writes() {
		return loop(ctx, out, log, c, probes, o, nil)
	}

	w := modbus.NewWriter(c)
	var touchedSetpoint, touchedMethod bool
	defer func() {
		rctx, cancel := context.WithTimeout(context.Background(), restoreTimeout)
		defer cancel()
		err = errors.Join(err, restore(rctx, out, c, w, touchedSetpoint, origSetpoint, touchedMethod, origMethod))
	}()

	if o.method != 0 {
		touchedMethod = true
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

	return loop(ctx, out, log, c, probes, o, writeSetpoint)
}

// loop samples every tick until o.duration has passed or ctx ends, writing the
// setpoint first in each tick of the write phase.
func loop(ctx context.Context, out io.Writer, log *csv.Writer, c *modbus.Client, probes []probe, o options, writeSetpoint func(context.Context) error) error {
	start := time.Now()
	t := time.NewTicker(tick)
	defer t.Stop()

	for {
		elapsed := time.Since(start)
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

		values := sample(ctx, c, probes)
		row := append([]string{time.Now().UTC().Format("2006-01-02T15:04:05.000Z"), fmt.Sprintf("%.1f", elapsed.Seconds()), phase}, values...)
		if err := log.Write(row); err != nil {
			return err
		}
		log.Flush()
		if err := log.Error(); err != nil {
			return err
		}
		fmt.Fprintf(out, "%6.1fs %-7s %s\n", elapsed.Seconds(), phase, strings.Join(values, "  "))

		if elapsed+tick > o.duration {
			return nil
		}
		select {
		case <-ctx.Done():
			fmt.Fprintln(out, "interrupted")

			return nil
		case <-t.C:
		}
	}
}

// restore writes back the words each touched register held before the run,
// setpoint first, and reads them back. A setpoint that cannot be restored is
// set to 0 instead, so the run never leaves a power order behind.
func restore(ctx context.Context, out io.Writer, c *modbus.Client, w *modbus.Writer, setpoint bool, origSetpoint []uint16, method bool, origMethod []uint16) error {
	var errs []error

	if setpoint {
		errs = append(errs, restoreSetpoint(ctx, out, c, w, origSetpoint))
	}

	if method {
		if err := w.WriteMultipleRegisters(ctx, loggerUnit, methodReg.Addr, origMethod); err != nil {
			errs = append(errs, fmt.Errorf("restore %s to %s: %w; set it by hand", methodReg, describe(methodReg, origMethod), err))
		}
		errs = append(errs, verify(ctx, out, c, methodReg, origMethod))
	}

	return errors.Join(errs...)
}

// restoreSetpoint writes the original setpoint back and reads it back. If the
// write fails or the read-back differs, for instance because the logger
// silently drops the "not set" sentinel, it writes 0 kW, so that no power order
// is left behind.
func restoreSetpoint(ctx context.Context, out io.Writer, c *modbus.Client, w *modbus.Writer, orig []uint16) error {
	err := w.WriteMultipleRegisters(ctx, loggerUnit, setpointReg.Addr, orig)
	if err == nil {
		if err = verify(ctx, out, c, setpointReg, orig); err == nil {
			return nil
		}
	} else {
		err = fmt.Errorf("restore %s: %w", setpointReg, err)
	}

	zero, _ := setpointReg.Encode(0)
	if zerr := w.WriteMultipleRegisters(ctx, loggerUnit, setpointReg.Addr, zero); zerr != nil {
		return errors.Join(err, fmt.Errorf("fallback %s = 0: %w; set it by hand", setpointReg, zerr))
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
	steps = append(steps, fmt.Sprintf("after %s restore the originals", o.duration))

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
	}

	return ""
}
