import { ChangeDetectionStrategy, Component, computed, inject, input } from '@angular/core';
import { TranslatePipe } from '@ngx-translate/core';
import { Language } from '../../../core/language';
import { TelemetrySnapshot } from '../../../core/types';
import { Badge, GK_LOCALE, NO_VALUE, fmtKw, fmtKwh, fmtPct } from '../../../kit';
import { Metric } from './metric';
import { isLive, pacDirection, pacFlow } from './telemetry';

/** Summary is the device's metric strip: all its batteries added together. */
@Component({
  selector: 'gk-monitor-summary',
  imports: [Metric, Badge, TranslatePipe],
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    <gk-metric [label]="'monitor.summary.remaining' | translate" [value]="remaining()"
      [hint]="'monitor.summary.remainingHint' | translate" />
    <gk-metric [label]="'monitor.summary.avgSoc' | translate" [value]="avgSoc()" />
    <gk-metric [label]="'monitor.summary.netFlow' | translate" [value]="netFlow()" [flow]="netFlowDir()?.flow"
      [flowLabel]="netFlowDir()?.label"
      [hint]="'monitor.summary.netFlowHint' | translate" />
    <div class="kv">
      <span class="k">{{ 'monitor.summary.status' | translate }}</span>
      <span class="states">
        @if (counts().charging) {
          <gk-badge status="charge">{{ 'monitor.summary.charging' | translate: { count: counts().charging } }}</gk-badge>
        }
        @if (counts().discharging) {
          <gk-badge status="discharge">{{ 'monitor.summary.discharging' | translate: { count: counts().discharging } }}</gk-badge>
        }
        @if (counts().idle) {
          <gk-badge status="offline">{{ 'monitor.summary.idle' | translate: { count: counts().idle } }}</gk-badge>
        }
        @if (counts().noReading) {
          <gk-badge status="warning">{{ 'monitor.summary.noReading' | translate: { count: counts().noReading } }}</gk-badge>
        }
      </span>
    </div>
  `,
  styles: `
    :host {
      display: grid;
      grid-template-columns: repeat(auto-fit, minmax(140px, 1fr));
      gap: var(--space-3) var(--space-6);
      padding: var(--space-4);
      background: var(--color-surface);
      border: 1px solid var(--color-border);
      border-radius: var(--radius);
    }
    .states {
      display: flex;
      flex-wrap: wrap;
      gap: var(--space-1);
      padding-top: 2px;
    }
  `,
})
export class Summary {
  readonly batteries = input.required<readonly TelemetrySnapshot[]>();

  private readonly locale = inject(GK_LOCALE);
  private readonly language = inject(Language);

  private readonly live = computed(() => this.batteries().filter(isLive));

  protected readonly remaining = computed(() => {
    const live = this.live();
    return live.length ? fmtKwh(this.locale(), live.reduce((s, b) => s + b.remaining_capacity_wh, 0)) : NO_VALUE;
  });

  protected readonly avgSoc = computed(() => {
    const live = this.live();
    return live.length ? fmtPct(this.locale(), live.reduce((s, b) => s + b.rsoc, 0) / live.length, 1) : NO_VALUE;
  });

  private readonly pac = computed(() => this.live().reduce((s, b) => s + b.pac_total_w, 0));

  protected readonly netFlow = computed(() =>
    this.live().length ? fmtKw(this.locale(), Math.abs(this.pac())) : NO_VALUE,
  );

  protected readonly netFlowDir = computed(() => {
    const dir = this.live().length ? pacDirection(this.pac()) : undefined;
    const flow = pacFlow(this.pac());
    return dir && flow ? { flow, label: this.language.t(`monitor.flow.${dir}`) } : undefined;
  });

  protected readonly counts = computed(() => {
    const live = this.live();
    const charging = live.filter((b) => b.battery_charging).length;
    const discharging = live.filter((b) => b.battery_discharging).length;
    return {
      charging,
      discharging,
      idle: live.length - charging - discharging,
      noReading: this.batteries().length - live.length,
    };
  });
}
