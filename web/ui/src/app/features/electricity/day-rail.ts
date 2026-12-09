import { ChangeDetectionStrategy, Component, computed, inject, input, signal } from '@angular/core';
import { TranslatePipe } from '@ngx-translate/core';
import { Language } from '../../core/language';
import { DayData, PriceLimits, ScheduleWindow, SessionRecord } from '../../core/types';
import { GK_LOCALE, Now, NumPipe, fmtNumber } from '../../kit';

/**
 * DayRail draws one 24-hour axis shared by every lane: the hourly price, the
 * windows the scheduler picked, and the sessions that actually ran. Reading
 * down a column answers "did it charge in the cheap hours?" without
 * cross-referencing three tables.
 */

const WIDTH = 1000;
// The right gutter fits the whole price-limit label inside the viewBox.
const PAD = { top: 18, right: 92, bottom: 22, left: 64 };
const PRICE_H = 150;
const LANE_H = 16;
const LANE_GAP = 5;
const LANE_LABEL_GAP = 10;
const CHART_W = WIDTH - PAD.left - PAD.right;
const BAR_W = CHART_W / 24;

type Kind = 'charge' | 'discharge';

interface Block {
  key: string;
  x: number;
  w: number;
  kind: Kind;
  open: boolean;
  title: string;
}

interface Lane {
  key: string;
  label: string;
  y: number;
  blocks: Block[];
}

function hourX(h: number): number {
  return PAD.left + (h / 24) * CHART_W;
}

function pad(n: number): string {
  return String(n).padStart(2, '0');
}

function clock(d: Date): string {
  return `${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

function hourSet(windows: ScheduleWindow[] | null): Set<number> {
  const set = new Set<number>();
  for (const w of windows ?? []) {
    for (let h = w.start_hour; h < w.end_hour; h++) set.add(h);
  }
  return set;
}

function niceStep(range: number, targetTicks: number): number {
  const rough = range / targetTicks;
  const mag = Math.pow(10, Math.floor(Math.log10(rough)));
  const norm = rough / mag;
  const step = norm <= 1.5 ? 1 : norm <= 3 ? 2 : norm <= 7 ? 5 : 10;
  return step * mag;
}

@Component({
  selector: 'gk-day-rail',
  imports: [TranslatePipe, NumPipe],
  changeDetection: ChangeDetectionStrategy.OnPush,
  templateUrl: './day-rail.html',
  styleUrl: './day-rail.css',
})
export class DayRail {
  readonly data = input.required<DayData>();
  /** Absent for a signed-out visitor: then the rail draws no limit lines. */
  readonly limits = input<PriceLimits | undefined>(undefined);
  readonly sessions = input<readonly SessionRecord[]>([]);
  /** Only today gets a "now" marker; tomorrow has no position in time yet. */
  readonly isToday = input(false);

  private readonly language = inject(Language);
  private readonly locale = inject(GK_LOCALE);
  private readonly clock = inject(Now);

  protected readonly width = WIDTH;
  protected readonly pad = PAD;
  protected readonly chartW = CHART_W;
  protected readonly barW = BAR_W;
  protected readonly laneH = LANE_H;
  protected readonly hover = signal<number | null>(null);

  private readonly scale = computed(() => {
    const s = this.data().stats;
    const max = Math.max(s.max_price_eur_mwh * 1.1, 1);
    const min = Math.min(0, s.min_price_eur_mwh);
    return { min, max, range: max - min || 1 };
  });

  protected priceY(v: number): number {
    const { min, range } = this.scale();
    return PAD.top + PRICE_H - ((v - min) / range) * PRICE_H;
  }

  protected readonly grid = computed(() => {
    const { min, max, range } = this.scale();
    const step = niceStep(range, 4);
    const out: { y: number; label: string }[] = [];
    for (let v = Math.ceil(min / step) * step; v <= max; v += step) {
      out.push({ y: this.priceY(v), label: v.toFixed(0) });
    }
    return out;
  });

  private readonly chargeHours = computed(() => hourSet(this.data().schedule.charge_windows));
  private readonly dischargeHours = computed(() => hourSet(this.data().schedule.discharge_windows));

  protected readonly bars = computed(() => {
    const zeroY = this.priceY(0);
    const ch = this.chargeHours();
    const dh = this.dischargeHours();
    return this.data().prices.map((p) => {
      const top = this.priceY(Math.max(p.price_eur_mwh, 0));
      const bottom = p.price_eur_mwh >= 0 ? zeroY : this.priceY(p.price_eur_mwh);
      return {
        hour: p.hour,
        x: hourX(p.hour) + 1,
        hitX: hourX(p.hour),
        y: Math.min(top, bottom),
        w: Math.max(BAR_W - 2, 1),
        h: Math.max(Math.abs(bottom - top), 1),
        kind: ch.has(p.hour) ? 'charge' : dh.has(p.hour) ? 'discharge' : 'neutral',
      };
    });
  });

  /** The two configured limits are the only reference lines: the ones a person can act on. */
  protected readonly limitLines = computed(() => {
    const l = this.limits();
    if (!l) return [];
    const t = (k: string, v: number) => this.language.t(k, { value: fmtNumber(this.locale(), v, 1) });
    const out: { kind: Kind; y: number; label: string }[] = [];
    if (l.charge_limit_eur_mwh > 0) {
      out.push({ kind: 'charge', y: this.priceY(l.charge_limit_eur_mwh), label: t('electricity.rail.chargeLimit', l.charge_limit_eur_mwh) });
    }
    if (l.discharge_limit_eur_mwh > 0) {
      out.push({ kind: 'discharge', y: this.priceY(l.discharge_limit_eur_mwh), label: t('electricity.rail.dischargeLimit', l.discharge_limit_eur_mwh) });
    }
    return out;
  });

  protected readonly lanes = computed<Lane[]>(() => {
    const top = PAD.top + PRICE_H + LANE_LABEL_GAP;
    const lanes = [this.planLane(), ...this.sessionLanes()].filter((l) => l.blocks.length > 0);
    return lanes.map((l, i) => ({ ...l, y: top + i * (LANE_H + LANE_GAP) }));
  });

  protected readonly lanesBottom = computed(() => {
    const lanes = this.lanes();
    const top = PAD.top + PRICE_H + LANE_LABEL_GAP;
    return lanes.length ? lanes[lanes.length - 1].y + LANE_H : top;
  });

  protected readonly height = computed(() => this.lanesBottom() + PAD.bottom);

  protected readonly nowX = computed(() => {
    const now = new Date(this.clock.now());
    return hourX(now.getHours() + now.getMinutes() / 60);
  });

  protected readonly hourTicks = [0, 3, 6, 9, 12, 15, 18, 21].map((h) => ({
    x: hourX(h) + BAR_W / 2,
    label: pad(h),
  }));

  protected readonly hovered = computed(() => {
    const h = this.hover();
    if (h === null) return null;
    const p = this.data().prices.find((x) => x.hour === h);
    if (!p) return null;
    return {
      hour: `${pad(p.hour)}:00`,
      price: p.price_eur_mwh,
      charge: this.chargeHours().has(p.hour),
      discharge: this.dischargeHours().has(p.hour),
      x: hourX(p.hour),
    };
  });

  protected readonly ariaLabel = computed(() =>
    this.language.t('electricity.rail.aria', { date: this.data().date }),
  );
  protected readonly nowLabel = computed(() => this.language.t('electricity.rail.now'));

  private planLane(): Omit<Lane, 'y'> {
    const s = this.data().schedule;
    const blocks: Block[] = [];
    const add = (w: ScheduleWindow, i: number, kind: Kind) =>
      blocks.push({
        key: `plan-${kind}-${i}`,
        x: hourX(w.start_hour),
        w: Math.max(hourX(w.end_hour) - hourX(w.start_hour), 2),
        kind,
        open: false,
        title: this.language.t(`electricity.rail.planned.${kind}`, {
          from: `${pad(w.start_hour)}:00`,
          to: `${pad(w.end_hour)}:00`,
          price: fmtNumber(this.locale(), w.avg_price_eur_mwh, 1),
        }),
      });
    (s.charge_windows ?? []).forEach((w, i) => add(w, i, 'charge'));
    (s.discharge_windows ?? []).forEach((w, i) => add(w, i, 'discharge'));
    return { key: 'plan', label: this.language.t('electricity.rail.plan'), blocks };
  }

  private sessionLanes(): Omit<Lane, 'y'>[] {
    const byBattery = new Map<string, Block[]>();
    const now = this.clock.now();
    const dayStart = new Date(`${this.data().date}T00:00:00`);
    const dayEnd = new Date(dayStart);
    dayEnd.setDate(dayEnd.getDate() + 1);
    const hourOf = (d: Date) =>
      d <= dayStart ? 0 : d >= dayEnd ? 24 : d.getHours() + d.getMinutes() / 60;
    for (const s of this.sessions()) {
      if (s.type !== 'charge' && s.type !== 'discharge') continue;
      const start = new Date(s.started_at);
      if (Number.isNaN(start.getTime())) continue;
      const open = !s.ended_at;
      const end = open ? new Date(now) : new Date(s.ended_at as string);
      if (Number.isNaN(end.getTime())) continue;
      // Sessions crossing midnight are clipped to this day's axis on either side.
      const valid = !Number.isNaN(dayStart.getTime());
      if (valid && (end < dayStart || start >= dayEnd)) continue;
      const from = valid ? hourOf(start) : start.getHours() + start.getMinutes() / 60;
      const rawTo = valid ? hourOf(end) : end.getHours() + end.getMinutes() / 60;
      const to = rawTo <= from ? Math.min(from + 0.05, 24) : rawTo;
      const blocks = byBattery.get(s.battery_name) ?? [];
      blocks.push({
        key: `s-${s.id}`,
        x: hourX(from),
        w: Math.max(hourX(to) - hourX(from), 2),
        kind: s.type,
        open,
        title: this.language.t(`electricity.rail.session.${s.type}`, {
          from: clock(start),
          to: open ? this.language.t('electricity.rail.now') : clock(end),
          energy: fmtNumber(this.locale(), s.energy_wh / 1000, 1),
          socStart: s.soc_start.toFixed(0),
          socEnd: s.soc_end.toFixed(0),
        }),
      });
      byBattery.set(s.battery_name, blocks);
    }
    return [...byBattery.entries()]
      .sort((a, b) => a[0].localeCompare(b[0]))
      .map(([name, blocks]) => ({ key: `bat-${name}`, label: name, blocks }));
  }
}
