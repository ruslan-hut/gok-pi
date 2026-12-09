import { ChangeDetectionStrategy, Component, DestroyRef, computed, inject, input, signal } from '@angular/core';
import { FormsModule } from '@angular/forms';
import { MatButtonModule } from '@angular/material/button';
import { MatFormFieldModule } from '@angular/material/form-field';
import { MatInputModule } from '@angular/material/input';
import { MatTooltip } from '@angular/material/tooltip';
import { TranslatePipe } from '@ngx-translate/core';
import { Language } from '../../../core/language';
import { BatteryConfig, TelemetrySnapshot } from '../../../core/types';
import { AlarmLevelPipe, AlarmStatusPipe, isSevere } from '../alarm-level';
import { Badge, BadgeStatus, GK_LOCALE, Icon, NO_VALUE, fmtKw, fmtKwh, fmtPct } from '../../../kit';
import { DeviceContext } from '../device-context';
import { Metric } from './metric';
import { Flow, gridDirection, isLive, operatingMode, pacDirection, pacFlow } from './telemetry';

interface Chip {
  status: BadgeStatus;
  icon: string;
  key: string;
  params?: Record<string, unknown>;
}

/**
 * BatteryCard is one battery: its state chips, live readings and every command,
 * all visible. Commands stay in place but disabled, with the reason, while the
 * session is read-only or the agent is offline.
 */
@Component({
  selector: 'gk-battery-card',
  imports: [FormsModule, MatButtonModule, MatFormFieldModule, MatInputModule, MatTooltip, TranslatePipe, Badge, Icon, Metric, AlarmLevelPipe, AlarmStatusPipe],
  changeDetection: ChangeDetectionStrategy.OnPush,
  templateUrl: './battery-card.html',
  styleUrl: './battery-card.css',
})
export class BatteryCard {
  readonly snapshot = input.required<TelemetrySnapshot>();
  readonly config = input<BatteryConfig>();
  readonly goalReachedToday = input(false);

  protected readonly ctx = inject(DeviceContext);
  private readonly locale = inject(GK_LOCALE);
  private readonly language = inject(Language);

  protected readonly power = signal<number | null>(500);
  protected readonly powerLimit = signal<number | null>(500);
  protected readonly socLimit = signal<number | null>(50);
  protected readonly sent = signal<string | null>(null);
  /** Commands are rare, so the card opens with them folded away. */
  protected readonly commandsOpen = signal(false);
  private sentTimer: ReturnType<typeof setTimeout> | undefined;

  constructor() {
    inject(DestroyRef).onDestroy(() => clearTimeout(this.sentTimer));
  }

  protected readonly disabled = computed(() => !this.ctx.online());
  protected readonly disabledReason = computed(() =>
    !this.ctx.online() ? 'monitor.commands.offlineHint' : null,
  );

  protected readonly powerInvalid = computed(() => !positive(this.power()));
  protected readonly limitsInvalid = computed(() => {
    const soc = this.socLimit();
    return !positive(this.powerLimit()) || soc == null || soc < 0 || soc > 100;
  });

  protected readonly live = computed(() => isLive(this.snapshot()));

  /** Vendor alarms, only while the reading is live: a resent reading's list may be stale. */
  protected readonly alarms = computed(() => (this.live() ? (this.snapshot().alarms ?? []) : []));
  protected readonly alarmStatus = computed<BadgeStatus>(() =>
    this.alarms().some((a) => isSevere(a.level)) ? 'fault' : 'warning',
  );
  protected readonly mode = computed(() => operatingMode(this.snapshot().operating_mode));

  /** Limits from config replace the manual limits form, as before. */
  protected readonly hasConfigLimits = computed(() => {
    const c = this.config();
    return !!c && ((c.power_limit ?? 0) > 0 || (c.soc_limit ?? 0) > 0);
  });

  protected readonly connection = computed<Chip>(() => {
    const status = this.snapshot().status || 'Disconnected';
    switch (status) {
      case 'Connected':
        return { status: 'ok', icon: 'link', key: 'monitor.battery.connected' };
      case 'Disabled':
        return { status: 'offline', icon: 'block', key: 'monitor.battery.disabled' };
      case 'Disconnected':
        return { status: 'fault', icon: 'link_off', key: 'monitor.battery.disconnected' };
      default:
        return { status: 'fault', icon: 'error', key: 'monitor.battery.otherStatus', params: { status } };
    }
  });

  protected readonly flow = computed<Chip>(() => {
    const s = this.snapshot();
    if (!this.live()) return { status: 'warning', icon: 'help', key: 'monitor.battery.noReading' };
    if (s.battery_discharging) return { status: 'discharge', icon: 'electric_bolt', key: 'monitor.battery.discharging' };
    if (s.battery_charging) return { status: 'charge', icon: 'battery_charging_full', key: 'monitor.battery.charging' };
    return { status: 'offline', icon: 'pause', key: 'monitor.battery.idle' };
  });

  protected readonly lastKnown = computed(() => (this.live() ? undefined : this.language.t('monitor.battery.lastKnown')));

  protected readonly readings = computed(() => {
    const s = this.snapshot();
    const l = this.locale();
    const live = this.live();
    const t = (k: string) => this.language.t(k);
    const flow = (f: Flow | undefined, word: string | undefined) =>
      live && f && word ? { flow: f, flowLabel: t(`monitor.flow.${word}`) } : {};
    const rows: { label: string; value: string; hint: string; qualifier?: string; flow?: Flow; flowLabel?: string }[] = [
      { label: 'RSoC', value: fmtPct(l, s.rsoc, 1), hint: t('monitor.battery.rsocHint'), qualifier: this.lastKnown() },
      { label: 'USoC', value: fmtPct(l, s.usoc, 1), hint: t('monitor.battery.usocHint'), qualifier: this.lastKnown() },
      {
        label: t('monitor.battery.remaining'),
        value: fmtKwh(l, s.remaining_capacity_wh),
        hint: t('monitor.battery.remainingHint'),
        qualifier: this.lastKnown(),
      },
      {
        label: t('monitor.battery.load'),
        value: live ? fmtKw(l, Math.abs(s.consumption_w)) : NO_VALUE,
        hint: t('monitor.battery.loadHint'),
      },
      {
        label: t('monitor.battery.ac'),
        value: live ? fmtKw(l, Math.abs(s.pac_total_w)) : NO_VALUE,
        hint: t('monitor.battery.acHint'),
        ...flow(pacFlow(s.pac_total_w), pacDirection(s.pac_total_w)),
      },
    ];
    if (s.production_w !== undefined) {
      rows.push({
        label: t('monitor.battery.solar'),
        value: live ? fmtKw(l, Math.abs(s.production_w)) : NO_VALUE,
        hint: t('monitor.battery.solarHint'),
      });
    }
    if (s.grid_feed_in_w !== undefined) {
      rows.push({
        label: t('monitor.battery.grid'),
        value: live ? fmtKw(l, Math.abs(s.grid_feed_in_w)) : NO_VALUE,
        hint: t('monitor.battery.gridHint'),
        ...flow(gridDirection(s.grid_feed_in_w), gridDirection(s.grid_feed_in_w)),
      });
    }
    const mode = this.mode();
    rows.push({
      label: t('monitor.battery.mode'),
      value: mode === 'other' ? (s.operating_mode ?? '') : t(`monitor.mode.${mode}`),
      hint: t('monitor.battery.modeHint'),
    });
    return rows;
  });

  protected async send(command: string, payload?: unknown): Promise<void> {
    const ok = await this.ctx.command(command, this.snapshot().name, payload);
    if (!ok) return;
    this.sent.set(command);
    clearTimeout(this.sentTimer);
    this.sentTimer = setTimeout(() => this.sent.set(null), 2000);
  }

  protected label(command: string, key: string): string {
    return this.sent() === command ? 'monitor.commands.sent' : key;
  }
}

function positive(v: number | null): boolean {
  return v != null && Number.isFinite(v) && v > 0;
}
