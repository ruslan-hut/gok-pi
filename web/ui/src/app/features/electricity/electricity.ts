import {
  ChangeDetectionStrategy,
  Component,
  DestroyRef,
  computed,
  effect,
  inject,
  signal,
} from '@angular/core';
import { NgTemplateOutlet } from '@angular/common';
import { MatButtonModule } from '@angular/material/button';
import { RouterLink } from '@angular/router';
import { TranslatePipe } from '@ngx-translate/core';
import { Api } from '../../core/api';
import { Language } from '../../core/language';
import { Notify } from '../../core/notify';
import { BatterySummary, PricesState, SessionsResponse } from '../../core/types';
import {
  Badge,
  Cell,
  DateRange,
  Empty,
  GK_LOCALE,
  Icon,
  NumPipe,
  PageHeader,
  Table,
  TableColumn,
  Time,
  fmtNumber,
  toISODate,
} from '../../kit';
import { DayCard } from './day-card';

const POLL_MS = 5 * 60 * 1000;
/** Sessions running now change by the minute, so the page refreshes faster. */
const ACTIVE_POLL_MS = 30 * 1000;
const MAX_EXPORT_DAYS = 90;

function dayBounds(daysAgo: number): { since: string; until: string } {
  const d = new Date();
  d.setHours(0, 0, 0, 0);
  d.setDate(d.getDate() - daysAgo);
  const next = new Date(d);
  next.setDate(next.getDate() + 1);
  return { since: d.toISOString(), until: next.toISOString() };
}

/**
 * ElectricityPage is the PVPC day: today's and tomorrow's hourly prices with
 * the scheduler's windows and the sessions that ran, the day's money per
 * battery, and the price export. Price limits are edited on Settings.
 */
@Component({
  selector: 'gk-electricity',
  imports: [
    TranslatePipe,
    RouterLink,
    NgTemplateOutlet,
    MatButtonModule,
    PageHeader,
    DayCard,
    Table,
    Cell,
    Badge,
    Empty,
    Icon,
    Time,
    DateRange,
    NumPipe,
  ],
  changeDetection: ChangeDetectionStrategy.OnPush,
  templateUrl: './electricity.html',
  styleUrl: './electricity.css',
})
export class ElectricityPage {
  private readonly api = inject(Api);
  private readonly notify = inject(Notify);
  private readonly language = inject(Language);
  private readonly locale = inject(GK_LOCALE);

  protected readonly state = signal<PricesState | null>(null);
  protected readonly today = signal<SessionsResponse | null>(null);
  protected readonly yesterday = signal<SessionsResponse | null>(null);
  protected readonly loading = signal(false);
  protected readonly error = signal<string | null>(null);
  protected readonly sessError = signal<string | null>(null);

  protected readonly hasActive = computed(
    () => this.today()?.summaries?.some((s) => s.active_charge || s.active_discharge) ?? false,
  );

  protected readonly exportMax = toISODate(new Date());
  protected readonly exportStart = signal(toISODate(new Date(Date.now() - 7 * 86400000)));
  protected readonly exportEnd = signal(this.exportMax);
  protected readonly exportError = signal<string | null>(null);

  protected readonly summaryColumns = computed<TableColumn[]>(() => {
    const t = (k: string) => this.language.t(`electricity.sessions.${k}`);
    return [
      { key: 'battery_name', label: t('battery') },
      { key: 'charge_energy_wh', label: t('charged'), unit: 'kWh', numeric: true },
      { key: 'charge_cost_eur', label: t('cost'), unit: '€', numeric: true },
      { key: 'discharge_energy_wh', label: t('discharged'), unit: 'kWh', numeric: true },
      { key: 'discharge_cost_eur', label: t('revenue'), unit: '€', numeric: true },
      { key: 'net_cost_eur', label: t('net'), unit: '€', numeric: true },
    ];
  });

  protected readonly trackSummary = (s: BatterySummary) => s.battery_name;

  private pricesSeq = 0;
  private sessionsSeq = 0;

  constructor() {
    const destroyRef = inject(DestroyRef);
    const timer = setInterval(() => this.load(), POLL_MS);
    effect((onCleanup) => {
      if (!this.hasActive()) return;
      const fast = setInterval(() => this.loadSessions(), ACTIVE_POLL_MS);
      onCleanup(() => clearInterval(fast));
    });
    destroyRef.onDestroy(() => clearInterval(timer));
    this.load();
  }

  protected async load(): Promise<void> {
    this.loading.set(true);
    await Promise.all([this.loadPrices(), this.loadSessions()]);
    this.loading.set(false);
  }

  private async loadPrices(): Promise<void> {
    const id = ++this.pricesSeq;
    try {
      const data = await this.api.fetchPrices();
      if (id !== this.pricesSeq) return;
      this.state.set(data);
      this.error.set(null);
    } catch (err) {
      if (id === this.pricesSeq) this.error.set(this.notify.errorText(err));
    }
  }

  private async loadSessions(): Promise<void> {
    const id = ++this.sessionsSeq;
    const today = dayBounds(0);
    const yesterday = dayBounds(1);
    await Promise.all([
      this.api
        .fetchSessions({ since: today.since })
        .then((data) => {
          if (id !== this.sessionsSeq) return;
          this.today.set(data);
          this.sessError.set(null);
        })
        .catch((err) => {
          if (id === this.sessionsSeq) this.sessError.set(this.notify.errorText(err));
        }),
      // Yesterday is context only; its failure is not worth a message.
      this.api
        .fetchSessions({ since: yesterday.since, until: yesterday.until })
        .then((data) => {
          if (id === this.sessionsSeq) this.yesterday.set(data);
        })
        .catch(() => undefined),
    ]);
  }

  protected summary(r: unknown): BatterySummary {
    return r as BatterySummary;
  }

  /** money renders an amount without its sign; zero means nothing happened. */
  protected money(eur: number): string {
    return eur ? fmtNumber(this.locale(), Math.abs(eur), 2) : '—';
  }

  /**
   * signed keeps the sign, which carries the meaning: charge cost is stored
   * negative and discharge revenue positive, so a positive net is a profit.
   */
  protected signed(eur: number): string {
    if (!eur) return '—';
    return `${eur > 0 ? '+' : '−'}${fmtNumber(this.locale(), Math.abs(eur), 2)}`;
  }

  protected energy(wh: number): string {
    return wh ? fmtNumber(this.locale(), wh / 1000, 1) : '—';
  }

  protected exportCsv(): void {
    this.exportError.set(null);
    const start = this.exportStart();
    const end = this.exportEnd();
    if (!start || !end) {
      this.exportError.set('electricity.export.needBoth');
      return;
    }
    if (end < start) {
      this.exportError.set('electricity.export.endBeforeStart');
      return;
    }
    const days = (new Date(end).getTime() - new Date(start).getTime()) / 86400000;
    if (days > MAX_EXPORT_DAYS) {
      this.exportError.set('electricity.export.tooLong');
      return;
    }
    location.href = this.api.exportPricesURL(start, end);
  }
}
