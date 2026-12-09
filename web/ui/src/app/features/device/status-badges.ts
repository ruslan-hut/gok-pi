import { ChangeDetectionStrategy, Component, computed, inject, input } from '@angular/core';
import { MatTooltip } from '@angular/material/tooltip';
import { TranslatePipe } from '@ngx-translate/core';
import { boardTitle } from '../../core/board';
import { Language } from '../../core/language';
import { AgentSpoolHealth, AgentSummaryWithDeviceName } from '../../core/types';
import { Badge, GK_LOCALE, fmtDate, fmtDuration, fmtNumber } from '../../kit';

/**
 * backlogWarnAfterSec matches the agent's own watchdog and the server's warning
 * threshold. Below it, a few pending snapshots are the normal flush interval.
 */
const backlogWarnAfterSec = 15 * 60;

/** fmtCompactAge trims "9h 0m" to "9h" for a badge read at a glance. */
function fmtCompactAge(seconds: number): string {
  const s = fmtDuration(seconds);
  return s.endsWith(' 0m') ? s.slice(0, -3) : s;
}

/**
 * StatusBadges separates what used to look like "the agent is fine": socket up
 * (Connected), socket up but nothing arriving (No telemetry), telemetry held on
 * the device (Backlog), and the board's active conditions.
 */
@Component({
  selector: 'gk-status-badges',
  imports: [Badge, MatTooltip, TranslatePipe],
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    <gk-badge [status]="online() ? 'ok' : 'offline'" [dot]="true">
      {{ (online() ? 'status.connected' : 'status.offline') | translate }}
    </gk-badge>
    @if (online() && agent().telemetry_stalled) {
      <gk-badge status="warning" [matTooltip]="stalledTitle()">{{ 'status.noTelemetry' | translate }}</gk-badge>
    }
    @if (backlog(); as b) {
      <gk-badge status="warning" [matTooltip]="b.title">{{ 'status.backlog' | translate: { age: b.age } }}</gk-badge>
    }
    @if (board()?.throttled?.under_voltage) {
      <gk-badge status="fault" [matTooltip]="boardText()">{{ 'board.underVoltage' | translate }}</gk-badge>
    }
    @if (throttling()) {
      <gk-badge status="warning" [matTooltip]="boardText()">{{ 'board.throttled' | translate }}</gk-badge>
    }
  `,
  styles: `
    :host {
      display: inline-flex;
      gap: var(--space-2);
      flex-wrap: wrap;
    }
  `,
})
export class StatusBadges {
  readonly agent = input.required<AgentSummaryWithDeviceName>();
  readonly online = input.required<boolean>();

  private readonly language = inject(Language);
  private readonly locale = inject(GK_LOCALE);

  /** A disconnected agent's last board reading is history, not an alarm. */
  protected readonly board = computed(() => (this.online() ? this.agent().board : undefined));
  protected readonly throttling = computed(() => {
    const t = this.board()?.throttled;
    return !!t && (t.throttled || t.freq_capped || t.soft_temp_limit);
  });
  protected readonly boardText = computed(() => {
    const b = this.board();
    return b ? boardTitle(b, (k, p) => this.language.t(k, p)) : '';
  });

  protected readonly stalledTitle = computed(() => {
    const at = this.agent().last_telemetry_at;
    return at
      ? this.language.t('status.lastTelemetryAt', { time: fmtDate(this.locale(), at) })
      : this.language.t('status.noTelemetryOnConnection');
  });

  protected readonly backlog = computed(() => {
    const spool = this.agent().spool;
    const age = spool?.oldest_undelivered_age_sec ?? 0;
    if (!spool || age < backlogWarnAfterSec) return null;
    return { age: fmtCompactAge(age), title: this.backlogTitle(spool, age) };
  });

  private backlogTitle(spool: AgentSpoolHealth, ageSec: number): string {
    const t = (k: string, p?: Record<string, unknown>) => this.language.t(k, p);
    const parts = [
      t('status.backlogPending', { count: fmtNumber(this.locale(), spool.pending) }),
      t('status.backlogOldest', { age: fmtDuration(ageSec) }),
    ];
    if (spool.last_delivery_at) {
      parts.push(t('status.backlogLastDelivery', { time: fmtDate(this.locale(), spool.last_delivery_at) }));
    }
    if (spool.flush_errors) parts.push(t('status.backlogFlushErrors', { count: spool.flush_errors }));
    if (spool.last_error) parts.push(t('status.backlogLastError', { error: spool.last_error }));
    return parts.join(' · ');
  }
}
