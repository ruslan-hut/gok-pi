import { ChangeDetectionStrategy, Component, computed, effect, inject, signal, untracked } from '@angular/core';
import { MatButtonModule } from '@angular/material/button';
import { TranslatePipe } from '@ngx-translate/core';
import { Api } from '../../../core/api';
import { Language } from '../../../core/language';
import { Notify } from '../../../core/notify';
import { SiteEvent } from '../../../core/types';
import { Badge, Cell, DatePipe, Icon, SegmentOption, Segmented, Table, TableColumn } from '../../../kit';
import { AlarmLevelPipe, AlarmStatusPipe } from '../alarm-level';
import { DeviceContext } from '../device-context';

type RangeDays = 7 | 30 | 90;

/**
 * AlarmHistory lists the device's stored events, newest first: alarms the
 * battery's own equipment reported and faults the control server observed.
 * It reads the server's store, so it works while the agent is offline.
 */
@Component({
  selector: 'gk-alarm-history',
  imports: [MatButtonModule, TranslatePipe, Badge, Cell, DatePipe, Icon, Segmented, Table, AlarmLevelPipe, AlarmStatusPipe],
  changeDetection: ChangeDetectionStrategy.OnPush,
  host: { class: 'card' },
  template: `
    <div class="card-header">
      <div class="title">
        <h2 class="card-title">{{ 'service.events.title' | translate }}</h2>
        <span class="sub">{{ 'service.events.sub' | translate }}</span>
      </div>
      <div class="row">
        <gk-segmented [options]="rangeOptions()" [value]="days()" (valueChange)="days.set($event ?? 30)"
          [ariaLabel]="'service.events.range' | translate" />
        <button matButton="outlined" type="button" (click)="refresh()" [disabled]="loading()">
          <gk-icon name="refresh" [size]="18" />{{ 'service.events.refresh' | translate }}
        </button>
      </div>
    </div>
    @if (error(); as e) {
      <div class="notice error">{{ e }}</div>
    }
    <gk-table [rows]="events()" [columns]="columns()" [compact]="true" [trackBy]="trackId" [loading]="loading()"
      [emptyText]="'service.events.empty' | translate">
      <ng-template gkCell="started_at" let-row>{{ row.started_at | gkDate: 'datetime' }}</ng-template>
      <ng-template gkCell="ended_at" let-row>
        @if (row.ended_at) {
          {{ row.ended_at | gkDate: 'datetime' }}
        } @else {
          <gk-badge status="fault">{{ 'service.events.active' | translate }}</gk-badge>
        }
      </ng-template>
      <ng-template gkCell="event" let-row>
        @if (row.kind === 'vendor_alarm') {
          <span class="name">{{ row.detail }}</span>
          <span class="meta">{{ row.device }} · {{ row.code }}</span>
        } @else {
          <span class="name">{{ 'alarm.kind.' + row.kind | translate }}</span>
          @if (row.detail) {
            <span class="meta">{{ row.detail }}</span>
          }
        }
      </ng-template>
      <ng-template gkCell="level" let-row>
        @if (row.kind === 'vendor_alarm') {
          <gk-badge [status]="row.level | alarmStatus">{{ row.level | alarmLevel | translate }}</gk-badge>
        }
      </ng-template>
      <ng-template gkCell="battery" let-row>{{ row.battery || '—' }}</ng-template>
    </gk-table>
  `,
  styles: `
    :host {
      display: flex;
      flex-direction: column;
      gap: var(--space-3);
    }
    .row {
      display: flex;
      align-items: center;
      flex-wrap: wrap;
      gap: var(--space-2);
    }
    .name {
      font-weight: 600;
      margin-right: var(--space-2);
    }
    .meta {
      color: var(--color-text-muted);
      font-size: var(--text-sm);
    }
  `,
})
export class AlarmHistory {
  private readonly ctx = inject(DeviceContext);
  private readonly api = inject(Api);
  private readonly language = inject(Language);
  private readonly notify = inject(Notify);

  protected readonly days = signal<RangeDays>(30);
  protected readonly events = signal<SiteEvent[]>([]);
  protected readonly loading = signal(false);
  protected readonly error = signal<string | null>(null);
  protected readonly trackId = (row: SiteEvent) => row.id;

  protected readonly rangeOptions = computed<SegmentOption<RangeDays>[]>(() =>
    ([7, 30, 90] as const).map((d) => ({ value: d, label: this.language.t('service.events.days', { days: d }) })),
  );

  protected readonly columns = computed<TableColumn[]>(() => {
    const t = (k: string) => this.language.t(`service.events.${k}`);
    return [
      { key: 'started_at', label: t('started') },
      { key: 'ended_at', label: t('ended') },
      { key: 'event', label: t('event') },
      { key: 'level', label: t('level') },
      { key: 'battery', label: t('battery') },
    ];
  });

  private request = 0;

  constructor() {
    effect(() => {
      const id = this.ctx.agentId();
      const days = this.days();
      if (id) untracked(() => this.fetch(id, days));
    });
  }

  protected refresh(): void {
    const id = this.ctx.agentId();
    if (id) this.fetch(id, this.days());
  }

  private async fetch(id: string, days: RangeDays): Promise<void> {
    const req = ++this.request;
    this.loading.set(true);
    this.error.set(null);
    const from = new Date(Date.now() - days * 86_400_000).toISOString();
    try {
      const events = await this.api.fetchAgentEvents(id, from);
      if (req === this.request) this.events.set(events);
    } catch (err) {
      if (req === this.request) this.error.set(this.notify.errorText(err));
    } finally {
      if (req === this.request) this.loading.set(false);
    }
  }
}
