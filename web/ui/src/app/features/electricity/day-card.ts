import { ChangeDetectionStrategy, Component, computed, inject, input } from '@angular/core';
import { TranslatePipe } from '@ngx-translate/core';
import { Language } from '../../core/language';
import { DayData, PriceLimits, SessionRecord } from '../../core/types';
import { Badge, Cell, DatePipe, Now, NumPipe, Table, TableColumn, fromISODate } from '../../kit';
import { DayRail } from './day-rail';

export interface WindowRow {
  key: string;
  type: 'charge' | 'discharge';
  window: string;
  avg: number;
  state: 'active' | 'next' | null;
}

function pad(n: number): string {
  return String(n).padStart(2, '0');
}

/**
 * DayCard is one price day: the stats strip, the rail, and the windows the
 * scheduler picked with the active or next one marked.
 */
@Component({
  selector: 'gk-day-card',
  imports: [TranslatePipe, DayRail, Table, Cell, Badge, NumPipe, DatePipe],
  changeDetection: ChangeDetectionStrategy.OnPush,
  templateUrl: './day-card.html',
  styleUrl: './day-card.css',
})
export class DayCard {
  readonly label = input.required<string>();
  readonly data = input.required<DayData>();
  readonly limits = input<PriceLimits | undefined>(undefined);
  readonly sessions = input<readonly SessionRecord[]>([]);
  readonly isToday = input(false);

  private readonly language = inject(Language);
  private readonly clock = inject(Now);

  protected readonly day = computed(() => fromISODate(this.data().date));

  protected readonly stats = computed(() => {
    const s = this.data().stats;
    return [
      { key: 'min', label: this.language.t('electricity.stats.min'), value: s.min_price_eur_mwh },
      { key: 'low', label: `P${s.charge_percentile}`, value: s.low_eur_mwh },
      { key: 'avg', label: this.language.t('electricity.stats.avg'), value: s.avg_price_eur_mwh },
      { key: 'high', label: `P${s.discharge_percentile}`, value: s.high_eur_mwh },
      { key: 'max', label: this.language.t('electricity.stats.max'), value: s.max_price_eur_mwh },
    ];
  });

  protected readonly columns = computed<TableColumn[]>(() => [
    { key: 'type', label: this.language.t('electricity.windows.type') },
    { key: 'window', label: this.language.t('electricity.windows.window') },
    { key: 'avg', label: this.language.t('electricity.windows.avg'), unit: '€/MWh', numeric: true },
    { key: 'state', label: '', width: '96px' },
  ]);

  protected readonly typeLabels = computed(() => {
    const s = this.data().stats;
    return {
      charge: this.language.t('electricity.windows.charge', { p: s.charge_percentile }),
      discharge: this.language.t('electricity.windows.discharge', { p: s.discharge_percentile }),
    };
  });

  protected readonly windows = computed<WindowRow[]>(() => {
    const s = this.data().schedule;
    const all = [
      ...(s.charge_windows ?? []).map((w, i) => ({ key: `c-${i}`, type: 'charge' as const, w })),
      ...(s.discharge_windows ?? []).map((w, i) => ({ key: `d-${i}`, type: 'discharge' as const, w })),
    ];
    let active = -1;
    let next = -1;
    if (this.isToday()) {
      const hour = new Date(this.clock.now()).getHours();
      active = all.findIndex(({ w }) => hour >= w.start_hour && hour < w.end_hour);
      if (active === -1) next = all.findIndex(({ w }) => w.start_hour > hour);
    } else {
      // Tomorrow: the first window is the next one.
      next = 0;
    }
    return all.map(({ key, type, w }, i) => ({
      key,
      type,
      window: `${pad(w.start_hour)}:00 — ${pad(w.end_hour)}:00`,
      avg: w.avg_price_eur_mwh,
      state: i === active ? 'active' : i === next ? 'next' : null,
    }));
  });

  protected readonly trackWindow = (row: WindowRow) => row.key;

  protected row(r: unknown): WindowRow {
    return r as WindowRow;
  }
}
