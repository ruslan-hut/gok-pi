import {
  ChangeDetectionStrategy,
  Component,
  DestroyRef,
  ElementRef,
  computed,
  inject,
  input,
  signal,
  viewChild,
  afterNextRender,
} from '@angular/core';
import { TranslatePipe } from '@ngx-translate/core';
import { TelemetryPoint } from '../../../core/types';
import { GK_LOCALE, fmtDate, fmtKw, fmtPct } from '../../../kit';

/**
 * HistoryChart plots charge level, battery power and site load on one shared
 * time axis, as two stacked panels rather than two y-scales on one plot. Battery
 * power splits at the zero line: out (discharge) above, in (charge) below. Load
 * is a thin neutral line: context, not a third identity. A coverage strip shows
 * the minutes the server actually received, so a hole reads as lost data.
 *
 * Drawn in viewBox units; below 560 px of rendered width a narrower geometry
 * keeps the panels tall enough and the type large enough to read.
 */

const WIDE_WIDTH = 1000;
const NARROW_WIDTH = 520;
const NARROW_BREAKPOINT = 560;

const PAD = { top: 16, right: 16, bottom: 20, left: 50 };
// The wide chart sits beside the battery column, so its panels are taller to
// fill that height; the narrow one keeps the phone-friendly proportions.
const SOC_H = { wide: 150, narrow: 96 };
const POWER_H = { wide: 210, narrow: 116 };
const PANEL_GAP = 34;
const COVERAGE_H = 5;
const GAP_MS = 3 * 60 * 1000;

interface Sample extends TelemetryPoint {
  t: number;
}

let nextId = 0;

@Component({
  selector: 'gk-history-chart',
  imports: [TranslatePipe],
  changeDetection: ChangeDetectionStrategy.OnPush,
  templateUrl: './history-chart.html',
  styleUrl: './history-chart.css',
})
export class HistoryChart {
  readonly points = input.required<readonly TelemetryPoint[]>();
  /** Window bounds in ms, so gaps at the edges are visible rather than cropped. */
  readonly from = input.required<number>();
  readonly to = input.required<number>();

  private readonly locale = inject(GK_LOCALE);
  private readonly host = viewChild.required<ElementRef<HTMLElement>>('box');
  private readonly width = signal(0);
  protected readonly hoverT = signal<number | null>(null);
  protected readonly uid = `hc${nextId++}`;
  protected readonly PAD = PAD;
  protected readonly COVERAGE_H = COVERAGE_H;

  constructor() {
    const destroyRef = inject(DestroyRef);
    afterNextRender(() => {
      const el = this.host().nativeElement;
      this.width.set(el.clientWidth);
      const ro = new ResizeObserver((entries) => {
        for (const e of entries) this.width.set(e.contentRect.width);
      });
      ro.observe(el);
      destroyRef.onDestroy(() => ro.disconnect());
    });
  }

  protected readonly compact = computed(() => this.width() > 0 && this.width() < NARROW_BREAKPOINT);

  protected readonly g = computed(() => {
    const W = this.compact() ? NARROW_WIDTH : WIDE_WIDTH;
    const SOC = this.compact() ? SOC_H.narrow : SOC_H.wide;
    const POWER = this.compact() ? POWER_H.narrow : POWER_H.wide;
    const from = this.from();
    const span = Math.max(this.to() - from, 1);
    const chartW = W - PAD.left - PAD.right;
    const samples: Sample[] = this.points()
      .map((p) => ({ ...p, t: new Date(p.bucket).getTime() }))
      .filter((s) => !Number.isNaN(s.t))
      .sort((a, b) => a.t - b.t);

    const x = (t: number) => PAD.left + ((t - from) / span) * chartW;
    const socTop = PAD.top;
    const socY = (v: number) => socTop + SOC - (clamp(v, 0, 100) / 100) * SOC;
    const powerTop = socTop + SOC + PANEL_GAP;
    const peak = Math.max(
      1000,
      ...samples.map((s) => Math.max(Math.abs(s.pac_min_w), Math.abs(s.pac_max_w), s.consumption_max_w)),
    );
    const scale = niceCeil(peak);
    const powerY = (v: number) => powerTop + POWER / 2 - (clamp(v, -scale, scale) / scale) * (POWER / 2);
    const zeroY = powerY(0);
    const coverageTop = powerTop + POWER + 12;
    const height = coverageTop + COVERAGE_H + PAD.bottom;

    const runs = splitRuns(samples).map((run) => ({
      socArea: areaPath(run, x, socY, (s) => s.usoc, socY(0)),
      socLine: linePath(run, x, socY, (s) => s.usoc),
      out: areaPath(run, x, powerY, (s) => Math.max(s.pac_avg_w, 0), zeroY),
      in: areaPath(run, x, powerY, (s) => Math.min(s.pac_avg_w, 0), zeroY),
      pac: linePath(run, x, powerY, (s) => s.pac_avg_w),
      load: linePath(run, x, powerY, (s) => s.consumption_avg_w),
      covX: x(run[0].t),
      covW: Math.max(x(run[run.length - 1].t) - x(run[0].t), 1.5),
    }));

    const l = this.locale();
    return {
      W,
      chartW,
      height,
      samples,
      x,
      socTop,
      socY,
      powerTop,
      powerBottom: powerTop + POWER,
      powerY,
      zeroY,
      coverageTop,
      runs,
      socTicks: [0, 50, 100].map((v) => ({ v, y: socY(v), label: v === 100 ? '100%' : String(v) })),
      powerTicks: [scale, -scale].map((v) => ({
        y: powerY(v) + (v > 0 ? 8 : -2),
        label: v > 0 ? fmtKw(l, v) : `−${fmtKw(l, -v).replace(' kW', '')}`,
      })),
      timeTicks: timeTicks(from, this.to(), this.compact(), l),
    };
  });

  protected readonly hovered = computed(() => {
    const t = this.hoverT();
    return t === null ? null : nearest(this.g().samples, t);
  });

  protected readonly readout = computed(() => {
    const p = this.hovered();
    if (!p) return null;
    const l = this.locale();
    const sameDay = new Date(p.t).toDateString() === new Date().toDateString();
    return {
      time: sameDay ? fmtDate(l, p.t, 'time') : `${fmtDate(l, p.t, 'day-month')} ${fmtDate(l, p.t, 'time')}`,
      soc: fmtPct(l, p.usoc),
      pac: fmtKw(l, Math.abs(p.pac_avg_w)),
      flow: p.pac_avg_w > 0 ? 'out' : p.pac_avg_w < 0 ? 'in' : null,
      load: fmtKw(l, p.consumption_avg_w),
      incomplete: p.samples > 0 && p.samples < 6 ? p.samples : null,
      x: this.g().x(p.t),
      socY: this.g().socY(p.usoc),
      pacY: this.g().powerY(p.pac_avg_w),
    };
  });

  protected move(e: MouseEvent): void {
    const svg = e.currentTarget as SVGSVGElement;
    const rect = svg.getBoundingClientRect();
    const g = this.g();
    const px = ((e.clientX - rect.left) / rect.width) * g.W;
    if (px < PAD.left || px > g.W - PAD.right) {
      this.hoverT.set(null);
      return;
    }
    this.hoverT.set(this.from() + ((px - PAD.left) / g.chartW) * Math.max(this.to() - this.from(), 1));
  }
}

/** splitRuns breaks the series where minutes are missing, so a gap stays a gap. */
function splitRuns(samples: Sample[]): Sample[][] {
  const runs: Sample[][] = [];
  let current: Sample[] = [];
  for (const s of samples) {
    const prev = current[current.length - 1];
    if (prev && s.t - prev.t > GAP_MS) {
      runs.push(current);
      current = [];
    }
    current.push(s);
  }
  if (current.length) runs.push(current);
  return runs;
}

function linePath(run: Sample[], x: (t: number) => number, y: (v: number) => number, v: (s: Sample) => number): string {
  return run.map((s, i) => `${i === 0 ? 'M' : 'L'}${x(s.t).toFixed(2)} ${y(v(s)).toFixed(2)}`).join(' ');
}

function areaPath(
  run: Sample[],
  x: (t: number) => number,
  y: (v: number) => number,
  v: (s: Sample) => number,
  base: number,
): string {
  if (!run.length) return '';
  const last = x(run[run.length - 1].t).toFixed(2);
  const first = x(run[0].t).toFixed(2);
  return `${linePath(run, x, y, v)} L${last} ${base.toFixed(2)} L${first} ${base.toFixed(2)} Z`;
}

function nearest(samples: Sample[], t: number): Sample | null {
  if (!samples.length) return null;
  let best = samples[0];
  let bestDist = Math.abs(best.t - t);
  for (const s of samples) {
    const d = Math.abs(s.t - t);
    if (d < bestDist) {
      best = s;
      bestDist = d;
    }
  }
  // Beyond a few minutes nothing is under the cursor: usually a gap.
  return bestDist <= 5 * 60 * 1000 ? best : null;
}

function timeTicks(from: number, to: number, compact: boolean, locale: string): { t: number; label: string }[] {
  const hours = (to - from) / 3_600_000;
  let stepH = hours <= 6 ? 1 : hours <= 30 ? 3 : hours <= 96 ? 12 : 24;
  if (compact) stepH *= 2;
  const step = stepH * 3_600_000;
  const first = new Date(from);
  first.setMinutes(0, 0, 0);
  let t = first.getTime();
  while (t < from) t += 3_600_000;
  while (new Date(t).getHours() % stepH !== 0 && t < to) t += 3_600_000;
  const ticks: { t: number; label: string }[] = [];
  for (; t <= to; t += step) {
    ticks.push({ t, label: stepH >= 24 ? fmtDate(locale, t, 'day-month') : fmtDate(locale, t, 'time') });
  }
  return ticks;
}

function clamp(v: number, min: number, max: number): number {
  return Math.min(Math.max(v, min), max);
}

/** niceCeil rounds the axis up in fine steps, so 2.2 kW does not jump to 5 kW. */
function niceCeil(v: number): number {
  const mag = Math.pow(10, Math.floor(Math.log10(v)));
  const norm = v / mag;
  const step = [1, 1.5, 2, 2.5, 3, 4, 5, 7.5, 10].find((s) => norm <= s) ?? 10;
  return step * mag;
}
