import { ChangeDetectionStrategy, Component, computed, inject } from '@angular/core';
import { TranslatePipe } from '@ngx-translate/core';
import { BatteryConfig, TelemetrySnapshot } from '../../../core/types';
import { Empty } from '../../../kit';
import { DeviceContext } from '../device-context';
import { BatteryCard } from './battery-card';
import { HistoryPanel } from './history-panel';
import { Recommendation } from './recommendation';
import { Summary } from './summary';

/**
 * MonitorPage is the device's live view: the metric strip, each battery with its
 * commands open, recorded history beside them, and tomorrow's advice below.
 */
@Component({
  selector: 'gk-monitor',
  imports: [TranslatePipe, Summary, BatteryCard, HistoryPanel, Recommendation, Empty],
  changeDetection: ChangeDetectionStrategy.OnPush,
  templateUrl: './monitor.html',
  styleUrl: './monitor.css',
})
export class MonitorPage {
  protected readonly ctx = inject(DeviceContext);

  /** Live batteries that are still in the config, by name. */
  protected readonly batteries = computed<TelemetrySnapshot[]>(() => {
    const agent = this.ctx.agent();
    if (!agent) return [];
    const configured = new Set((this.ctx.config()?.batteries ?? []).map((b) => b.name));
    return Object.values(agent.telemetry ?? {})
      .filter((s) => configured.has(s.name))
      .sort((a, b) => a.name.localeCompare(b.name));
  });

  /**
   * History follows the configured batteries, not live telemetry: an agent whose
   * telemetry stopped has no live snapshots, and that is when history matters.
   */
  protected readonly historyNames = computed<string[]>(() => {
    const configured = this.ctx.batteryNames();
    return configured.length ? configured : this.batteries().map((b) => b.name);
  });

  protected readonly configByName = computed(() => {
    const m = new Map<string, BatteryConfig>();
    for (const b of this.ctx.config()?.batteries ?? []) m.set(b.name, b);
    return m;
  });

  /** Batteries with a run-once schedule whose goal was reached today. */
  protected readonly goalToday = computed(() => {
    const reached = this.ctx.agent()?.schedule_goal_reached;
    const schedules = this.ctx.config()?.schedules ?? [];
    const out = new Set<string>();
    if (!reached) return out;
    const today = new Date().toDateString();
    for (const s of schedules) {
      if (!s.run_once) continue;
      const at = reached[s.name ?? ''];
      if (at && new Date(at).toDateString() === today) out.add(s.battery_name);
    }
    return out;
  });
}
