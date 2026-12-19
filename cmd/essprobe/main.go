// Command essprobe is a read-only diagnostic for Huawei LUNA2000B energy
// storage systems reachable over Modbus-TCP, and for the SmartLogger and power
// meter in front of them.
//
// It exists to answer, without changing anything about the equipment, the
// questions that have to be settled before an agent is pointed at a site:
// what actually answers on the endpoint, whether the point table in
// battery/driver/huawei matches the installation, which way the sign of the
// charge/discharge power runs, and whether something else on the network is
// already dispatching the ESS.
//
// It cannot write. The Modbus client it uses implements only function codes
// 0x03 and 0x2B, so no code path in this binary can alter the state of the
// equipment it is pointed at. That is what makes it safe to run against a site
// in production service.
//
// -device selects the point table: "ess" for a LUNA2000B cabinet (the
// default), "logger" for the SmartLogger itself at unit 0, "meter" for the
// power meter on its RS485 address.
//
// Usage:
//
//	essprobe -addr 10.0.0.5:502 -unit 5 identify
//	essprobe -addr 10.0.0.5:502 -unit 0 -device logger dump
//	essprobe -addr 10.0.0.5:502 dump [-json] [-all]
//	essprobe -addr 10.0.0.5:502 watch [-interval 10s] [-out obs.jsonl] [-duration 24h]
//	essprobe -addr 10.0.0.5:502 alarms
//	essprobe -addr 10.0.0.5:502 -unit 0 scan -from 40000 -to 49999 [-block 64] [-pause 50ms] [-out a.tsv]
//	essprobe -addr 10.0.0.5:502 -unit 0 -device logger scan -from 40000 -to 49999 -skip-known-measurements -out a.tsv
//
// scan reads a raw address range with 0x03 and no point table, to find
// registers the documents do not list. A refused block is split until the
// refused addresses are isolated, so its readable neighbours are kept; the
// refused ones are listed as ranges in the header. Every readable register is
// one line, addr<TAB>raw-hex<TAB>uint16<TAB>int16, in address order, and header
// lines start with '#', so two scans compare directly:
//
//	diff <(grep -v '^#' before.tsv) <(grep -v '^#' after.tsv)
//
// To tell a setting from a measurement, take two scans with nothing changed
// (base1, base2) and one after the change (after); the candidates are the
// addresses that differ between base2 and after but not between base1 and base2:
//
//	diff <(grep -v '^#' base1.tsv) <(grep -v '^#' base2.tsv) | awk '/^[<>]/{print $2}' | sort -u > noisy
//	diff <(grep -v '^#' base2.tsv) <(grep -v '^#' after.tsv) | awk 'NR==FNR{n[$1];next} /^[<>]/ && !($2 in n)' noisy -
//
// -skip-known-measurements leaves out the read-only registers of the -device
// point table (they are still read, only not printed).
//
// Connecting consumes a client slot on the endpoint. If the installation has an
// EMS of its own and the endpoint permits few concurrent clients, that is not
// free: the probe therefore holds a single connection and reuses it rather than
// dialling per request.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"gok-pi/internal/modbus"
)

const usage = `essprobe is a read-only Modbus-TCP diagnostic for Huawei LUNA2000B systems.

Usage:
  essprobe [flags] <command>

Commands:
  identify   report what answers on the endpoint: vendor, product, device list, nameplate check
  dump       read the point table once and print name, raw value and decoded value
  watch      poll telemetry, setpoints and alarms, appending one JSON object per sample
  alarms     read the alarm words and list the alarms currently raised
  scan       read a raw register range (-from, -to) without a point table, one line per readable register

Devices (-device):
  ess        LUNA2000B cabinet (default)
  logger     SmartLogger at unit 0: plant-level ESS telemetry and dispatch registers
  meter      power meter behind the SmartLogger, at its RS485 address

Flags:
`

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "essprobe:", err)
		os.Exit(1)
	}
}

func run() error {
	var (
		addr    = flag.String("addr", "", "ESS endpoint as host:port (port 502 unless the site says otherwise)")
		unit    = flag.Uint("unit", 0, "Modbus unit id; 0 is the directly connected node")
		devName = flag.String("device", "ess", "point table to read with: "+deviceNames())
		timeout = flag.Duration("timeout", 5*time.Second, "per-request timeout")
		retries = flag.Int("retries", 2, "retries for a request the device rejects as busy or times out")

		asJSON   = flag.Bool("json", false, "dump: emit JSON instead of a table")
		all      = flag.Bool("all", false, "dump: read every documented register, not just the observation set")
		interval = flag.Duration("interval", 10*time.Second, "watch: seconds between samples")
		duration = flag.Duration("duration", 0, "watch: stop after this long (0 runs until interrupted)")
		out      = flag.String("out", "", "watch: append JSON Lines to this file; scan: write to this file (stdout if empty)")

		from     = flag.Uint("from", 40000, "scan: first register address")
		to       = flag.Uint("to", 49999, "scan: last register address, inclusive")
		block    = flag.Uint("block", 64, "scan: registers per request, 1..125")
		pause    = flag.Duration("pause", 50*time.Millisecond, "scan: pause between requests")
		skipMeas = flag.Bool("skip-known-measurements", false, "scan: leave out read-only registers of the -device point table")
	)

	flag.Usage = func() {
		fmt.Fprint(flag.CommandLine.Output(), usage)
		flag.PrintDefaults()
	}
	flag.Parse()
	cmd := flag.Arg(0)
	// flag stops at the first non-flag argument; accept flags after the command too.
	if flag.NArg() > 1 {
		if err := flag.CommandLine.Parse(flag.Args()[1:]); err != nil {
			return err
		}
		if flag.NArg() > 0 {
			return fmt.Errorf("unexpected arguments: %v", flag.Args())
		}
	}

	if *addr == "" {
		flag.Usage()

		return errors.New("-addr is required")
	}
	if *unit > 255 {
		return fmt.Errorf("unit %d is out of range", *unit)
	}

	dev, ok := devices[*devName]
	if !ok {
		return fmt.Errorf("unknown device %q; want one of %s", *devName, deviceNames())
	}

	if cmd == "" {
		flag.Usage()

		return errors.New("a command is required")
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	client := modbus.New(*addr, *timeout)
	defer func() { _ = client.Close() }()

	r := &reader{client: client, unit: uint8(*unit), retries: *retries}

	switch cmd {
	case "identify":
		return identify(ctx, r, dev, os.Stdout)
	case "dump":
		return dump(ctx, r, dev, os.Stdout, *asJSON, *all)
	case "watch":
		return watch(ctx, r, dev, watchOptions{
			interval: *interval,
			duration: *duration,
			path:     *out,
			log:      os.Stderr,
		})
	case "alarms":
		return alarms(ctx, r, dev, os.Stdout)
	case "scan":
		return runScan(ctx, r, dev, *devName, *from, *to, *block, *pause, *skipMeas, *out)
	default:
		flag.Usage()

		return fmt.Errorf("unknown command %q", cmd)
	}
}

// runScan validates the scan flags and runs scan to stdout or to -out.
func runScan(ctx context.Context, r *reader, dev *device, devName string,
	from, to, block uint, pause time.Duration, skipMeas bool, path string,
) error {
	if from > 0xFFFF || to > 0xFFFF {
		return fmt.Errorf("scan range %d-%d is outside 0-65535", from, to)
	}
	if from > to {
		return fmt.Errorf("-from %d is after -to %d", from, to)
	}
	if block == 0 || block > modbus.MaxReadCount {
		return fmt.Errorf("-block %d out of range 1..%d", block, modbus.MaxReadCount)
	}
	if pause < 0 {
		return fmt.Errorf("-pause %s is negative", pause)
	}

	opts := scanOptions{
		from:   uint16(from),
		to:     uint16(to),
		block:  uint16(block),
		pause:  pause,
		device: devName,
	}
	if skipMeas {
		opts.skip = knownMeasurements(dev)
		opts.skipNote = "read-only registers of the " + devName + " point table"
	}

	out := io.Writer(os.Stdout)
	if path != "" {
		f, err := os.Create(path)
		if err != nil {
			return err
		}
		defer func() { _ = f.Close() }()
		out = f
	}

	if err := scanRange(ctx, r, out, opts); err != nil {
		return err
	}

	if f, ok := out.(*os.File); ok && f != os.Stdout {
		return f.Close()
	}

	return nil
}
