package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sort"
	"time"

	"gok-pi/battery/driver/huawei"
	"gok-pi/internal/modbus"
)

// scan reads a raw address range with 0x03 only, without any point table, to
// find registers the documents do not list: the battery working mode the
// SmartLogger web UI switches is one (P-257). Two scans taken either side of a
// change in the UI, compared with diff, show which addresses moved.

const (
	// bisectLeaf is the block size below which a refused block is read one
	// register at a time instead of being halved again. A fully refused block
	// of n registers then costs about n+2n/bisectLeaf requests, not 2n-1.
	bisectLeaf = 8
	// maxTransportFailures consecutive requests without any answer abort the
	// scan: the endpoint is gone, and waiting out the timeout on every
	// remaining block helps nobody.
	maxTransportFailures = 3
)

// scanOptions configures one scan.
type scanOptions struct {
	from, to uint16        // inclusive range
	block    uint16        // registers per request, 1..modbus.MaxReadCount
	pause    time.Duration // between requests
	skip     map[uint16]bool
	skipNote string // what skip holds, for the header
	device   string
	now      func() time.Time
}

// scanResult is what a scan found.
type scanResult struct {
	values     map[uint16]uint16
	unreadable map[uint16]string
	requests   int
	started    time.Time
	finished   time.Time
	abortErr   error
}

type scanner struct {
	r        *reader
	opts     scanOptions
	res      *scanResult
	sent     bool
	failures int
}

// scanRange reads opts.from..opts.to in blocks of opts.block, bisecting refused
// blocks so readable registers next to refused ones are kept, and writes the
// result to out. A scan cut short, by an interrupt or by the endpoint going
// away, still writes what it read, marked incomplete, and returns the error.
func scanRange(ctx context.Context, r *reader, out io.Writer, opts scanOptions) error {
	if opts.from > opts.to {
		return fmt.Errorf("scan range %d-%d is empty", opts.from, opts.to)
	}
	if opts.block == 0 || opts.block > modbus.MaxReadCount {
		return fmt.Errorf("block %d out of range 1..%d", opts.block, modbus.MaxReadCount)
	}
	if opts.now == nil {
		opts.now = func() time.Time { return time.Now().UTC() }
	}

	s := &scanner{r: r, opts: opts, res: &scanResult{
		values:     map[uint16]uint16{},
		unreadable: map[uint16]string{},
		started:    opts.now(),
	}}

	err := s.run(ctx)
	s.res.finished = opts.now()
	s.res.abortErr = err

	if werr := writeScan(out, r, opts, s.res); werr != nil {
		return werr
	}

	return err
}

func (s *scanner) run(ctx context.Context) error {
	for a := int(s.opts.from); a <= int(s.opts.to); a += int(s.opts.block) {
		n := min(int(s.opts.block), int(s.opts.to)-a+1)
		if err := s.readSpan(ctx, uint16(a), uint16(n)); err != nil {
			return err
		}
	}

	return nil
}

// readSpan reads addr..addr+count-1, splitting it when the device refuses it.
func (s *scanner) readSpan(ctx context.Context, addr, count uint16) error {
	words, err := s.read(ctx, addr, count)
	if ctx.Err() != nil {
		return ctx.Err()
	}

	var exc modbus.Exception
	switch {
	case err == nil:
		s.failures = 0
		for i, w := range words {
			s.res.values[addr+uint16(i)] = w
		}

		return nil
	case errors.As(err, &exc):
		// The device answered and refused. One bad address refuses the whole
		// request, so narrow it down.
		s.failures = 0
		if count == 1 {
			s.res.unreadable[addr] = exceptionLabel(exc)

			return nil
		}
		if count <= bisectLeaf {
			for i := range count {
				if err := s.readSpan(ctx, addr+i, 1); err != nil {
					return err
				}
			}

			return nil
		}
		half := count / 2
		if err := s.readSpan(ctx, addr, half); err != nil {
			return err
		}

		return s.readSpan(ctx, addr+half, count-half)
	default:
		// No answer at all, after retries. Splitting would only multiply the
		// timeouts, so the span is recorded as it stands.
		for i := range count {
			s.res.unreadable[addr+i] = "no answer"
		}
		s.failures++
		if s.failures >= maxTransportFailures {
			return fmt.Errorf("%d requests in a row went unanswered, last at %d+%d: %w", s.failures, addr, count, err)
		}

		return nil
	}
}

// read issues one 0x03 through the reader's retrying path, pausing before
// every request but the first so the endpoint is shared politely with the
// agent that also polls it.
func (s *scanner) read(ctx context.Context, addr, count uint16) ([]uint16, error) {
	if s.sent && s.opts.pause > 0 {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(s.opts.pause):
		}
	}
	s.sent = true
	s.res.requests++

	return s.r.readBlock(ctx, huawei.Block{Addr: addr, Count: count})
}

// exceptionLabel is the short form of an exception used in the unreadable list.
func exceptionLabel(e modbus.Exception) string {
	if name, ok := exceptionNames[e]; ok {
		return fmt.Sprintf("0x%02X %s", uint8(e), name)
	}

	return fmt.Sprintf("0x%02X", uint8(e))
}

var exceptionNames = map[modbus.Exception]string{
	modbus.ExceptionInvalidFunction:   "invalid function",
	modbus.ExceptionInvalidAddress:    "invalid address",
	modbus.ExceptionInvalidValue:      "invalid value",
	modbus.ExceptionSlaveFailure:      "slave failure",
	modbus.ExceptionSlaveBusy:         "busy",
	modbus.ExceptionNoPermission:      "no permission",
	modbus.ExceptionSouthboundTimeout: "southbound timeout",
	modbus.ExceptionInternalTimeout:   "internal timeout",
}

// writeScan prints the header, the unreadable ranges as comments, and one line
// per readable register in address order:
//
//	addr<TAB>raw-hex<TAB>uint16<TAB>int16
//
// Comment lines start with '#', so `grep -v '^#'` leaves only the values and
// two scans compare with diff.
func writeScan(out io.Writer, r *reader, opts scanOptions, res *scanResult) error {
	addrs := make([]int, 0, len(res.values))
	skipped := 0
	for a := range res.values {
		if opts.skip[a] {
			skipped++

			continue
		}
		addrs = append(addrs, int(a))
	}
	sort.Ints(addrs)

	ranges := unreadableRanges(res.unreadable)

	fmt.Fprintf(out, "# essprobe scan, read-only (0x03)\n")
	fmt.Fprintf(out, "# endpoint %s unit %d device %s\n", r.client.Addr(), r.unit, opts.device)
	fmt.Fprintf(out, "# range %d-%d block %d pause %s\n", opts.from, opts.to, opts.block, opts.pause)
	fmt.Fprintf(out, "# started %s finished %s\n",
		res.started.Format(time.RFC3339), res.finished.Format(time.RFC3339))
	fmt.Fprintf(out, "# readable %d unreadable %d in %d ranges, requests %d\n",
		len(res.values), len(res.unreadable), len(ranges), res.requests)
	if opts.skip != nil {
		fmt.Fprintf(out, "# skipped %d readable registers: %s\n", skipped, opts.skipNote)
	}
	if res.abortErr != nil {
		fmt.Fprintf(out, "# INCOMPLETE: %v\n", res.abortErr)
	}
	for _, rg := range ranges {
		if rg.from == rg.to {
			fmt.Fprintf(out, "# unreadable %d %s\n", rg.from, rg.reason)
		} else {
			fmt.Fprintf(out, "# unreadable %d-%d %s\n", rg.from, rg.to, rg.reason)
		}
	}

	for _, a := range addrs {
		v := res.values[uint16(a)]
		if _, err := fmt.Fprintf(out, "%d\t0x%04X\t%d\t%d\n", a, v, v, int16(v)); err != nil {
			return err
		}
	}

	return nil
}

type addrRange struct {
	from, to uint16
	reason   string
}

// unreadableRanges folds consecutive addresses with the same reason into ranges.
func unreadableRanges(m map[uint16]string) []addrRange {
	addrs := make([]int, 0, len(m))
	for a := range m {
		addrs = append(addrs, int(a))
	}
	sort.Ints(addrs)

	var out []addrRange
	for _, a := range addrs {
		reason := m[uint16(a)]
		if n := len(out); n > 0 && int(out[n-1].to)+1 == a && out[n-1].reason == reason {
			out[n-1].to = uint16(a)

			continue
		}
		out = append(out, addrRange{from: uint16(a), to: uint16(a), reason: reason})
	}

	return out
}

// knownMeasurements is every address covered by a read-only register of the
// device's point table: telemetry that moves on its own and would only add
// noise to a diff between two scans.
func knownMeasurements(d *device) map[uint16]bool {
	skip := map[uint16]bool{}
	for _, reg := range d.all() {
		if reg.Access != huawei.RO {
			continue
		}
		for i := range reg.Words() {
			skip[reg.Addr+i] = true
		}
	}

	return skip
}
