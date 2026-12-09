import { ChangeDetectionStrategy, Component, computed, effect, inject, signal, untracked } from '@angular/core';
import { MatButtonModule } from '@angular/material/button';
import { MatFormFieldModule } from '@angular/material/form-field';
import { MatSelectModule } from '@angular/material/select';
import { MatTooltip } from '@angular/material/tooltip';
import { RouterLink } from '@angular/router';
import { TranslatePipe } from '@ngx-translate/core';
import { Agents, deviceLabel } from '../../core/agents';
import { Api } from '../../core/api';
import { Language } from '../../core/language';
import { Notify } from '../../core/notify';
import { DBRecordsQuery, DBRecordsResponse, DBStats, SessionRecord } from '../../core/types';
import {
  Badge,
  Cell,
  DatePipe,
  DateRange,
  GK_LOCALE,
  Icon,
  KwPipe,
  NumPipe,
  PageHeader,
  Segmented,
  SegmentOption,
  Table,
  TableColumn,
  Time,
  fmtBytes,
  fmtDuration,
  fromISODate,
} from '../../kit';

const PAGE_SIZE = 50;

type TypeFilter = '' | 'charge' | 'discharge';
type StatusFilter = '' | 'open' | 'closed';

/**
 * SessionsPage is the session database: totals on top, filters in one row,
 * then the records a server page at a time. Clicking a row shows its details
 * beside the table.
 */
@Component({
  selector: 'gk-sessions',
  imports: [
    RouterLink,
    TranslatePipe,
    MatButtonModule,
    MatFormFieldModule,
    MatSelectModule,
    MatTooltip,
    PageHeader,
    Badge,
    Table,
    Cell,
    Time,
    Icon,
    Segmented,
    DateRange,
    KwPipe,
    NumPipe,
    DatePipe,
  ],
  changeDetection: ChangeDetectionStrategy.OnPush,
  templateUrl: './sessions.html',
  styleUrl: './sessions.css',
})
export class SessionsPage {
  private readonly api = inject(Api);
  private readonly agents = inject(Agents);
  private readonly language = inject(Language);
  private readonly notify = inject(Notify);
  private readonly locale = inject(GK_LOCALE);

  protected readonly agentId = signal('');
  protected readonly type = signal<TypeFilter>('');
  protected readonly status = signal<StatusFilter>('');
  protected readonly dateFrom = signal('');
  protected readonly dateTo = signal('');
  protected readonly page = signal(0);

  protected readonly data = signal<DBRecordsResponse | null>(null);
  protected readonly dbStats = signal<DBStats | null>(null);
  protected readonly loading = signal(false);
  protected readonly error = signal<string | null>(null);
  protected readonly selected = signal<SessionRecord | null>(null);

  protected readonly pageSize = PAGE_SIZE;

  protected readonly typeOptions = computed<SegmentOption<TypeFilter>[]>(() => [
    { value: '', label: this.language.t('sessions.filter.allTypes') },
    { value: 'charge', label: this.language.t('sessions.type.charge') },
    { value: 'discharge', label: this.language.t('sessions.type.discharge') },
  ]);

  protected readonly statusOptions = computed<SegmentOption<StatusFilter>[]>(() => [
    { value: '', label: this.language.t('sessions.filter.allStatuses') },
    { value: 'open', label: this.language.t('sessions.status.open') },
    { value: 'closed', label: this.language.t('sessions.status.closed') },
  ]);

  protected readonly agentOptions = computed(() =>
    (this.data()?.agents ?? []).map((id) => ({ id, label: deviceLabel(this.agents.get(id), id) })),
  );

  protected readonly filtered = computed(
    () => !!(this.agentId() || this.type() || this.status() || this.dateFrom() || this.dateTo()),
  );

  protected readonly columns = computed<TableColumn[]>(() => {
    const t = (k: string) => this.language.t(`sessions.col.${k}`);
    return [
      { key: 'id', label: '#', numeric: true, width: '64px' },
      { key: 'battery_name', label: t('battery') },
      { key: 'type', label: t('type') },
      { key: 'agent_id', label: t('device') },
      { key: 'started_at', label: t('started') },
      { key: 'duration_seconds', label: t('duration'), numeric: true },
      { key: 'energy_wh', label: t('energy'), unit: 'kWh', numeric: true },
      { key: 'soc', label: t('soc'), unit: '%', numeric: true, hideOnMobile: true },
      { key: 'cost_eur', label: t('cost'), unit: '€', numeric: true },
      { key: 'status', label: t('status') },
    ];
  });

  protected readonly statsView = computed(() => {
    const s = this.dbStats();
    if (!s) return null;
    return {
      size: fmtBytes(this.locale(), s.file_size_bytes),
      total: s.total_sessions,
      open: s.open_sessions,
      oldest: s.oldest_session,
      newest: s.newest_session,
    };
  });

  protected readonly trackRecord = (r: SessionRecord) => r.id;

  constructor() {
    this.api
      .fetchDBStats()
      .then((s) => this.dbStats.set(s.stats))
      .catch(() => undefined);

    // Any filter change starts again from the first page.
    effect(() => {
      this.agentId();
      this.type();
      this.status();
      this.dateFrom();
      this.dateTo();
      untracked(() => {
        this.page.set(0);
        this.selected.set(null);
      });
    });

    effect((onCleanup) => {
      const query = this.query();
      let stale = false;
      onCleanup(() => (stale = true));
      untracked(() => this.load(query, () => stale));
    });
  }

  private query(): DBRecordsQuery {
    const from = fromISODate(this.dateFrom());
    const to = fromISODate(this.dateTo());
    if (to) to.setHours(23, 59, 59, 999);
    return {
      agent_id: this.agentId() || undefined,
      type: this.type() || undefined,
      status: this.status() || undefined,
      date_from: from ? from.toISOString() : undefined,
      date_to: to ? to.toISOString() : undefined,
      limit: PAGE_SIZE,
      offset: this.page() * PAGE_SIZE,
    };
  }

  private async load(query: DBRecordsQuery, isStale: () => boolean): Promise<void> {
    this.loading.set(true);
    this.error.set(null);
    try {
      const res = await this.api.fetchDBRecords(query);
      if (!isStale()) this.data.set(res);
    } catch (err) {
      if (!isStale()) this.error.set(this.notify.errorText(err));
    } finally {
      if (!isStale()) this.loading.set(false);
    }
  }

  protected clear(): void {
    this.agentId.set('');
    this.type.set('');
    this.status.set('');
    this.dateFrom.set('');
    this.dateTo.set('');
  }

  protected setPage(p: number): void {
    this.selected.set(null);
    this.page.set(p);
  }

  protected select(row: SessionRecord): void {
    this.selected.set(this.selected()?.id === row.id ? null : row);
  }

  protected rec(row: unknown): SessionRecord {
    return row as SessionRecord;
  }

  protected label(agentId: string): string {
    return deviceLabel(this.agents.get(agentId), agentId);
  }

  protected duration(s: number | undefined): string {
    return s ? fmtDuration(s) : '—';
  }

  protected kwh(wh: number | null | undefined): number | null {
    return wh != null ? wh / 1000 : null;
  }

  protected signed(eur: number): string {
    return eur > 0 ? '+' : '';
  }
}
