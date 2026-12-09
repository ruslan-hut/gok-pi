import { ChangeDetectionStrategy, Component, computed, effect, inject, signal } from '@angular/core';
import { MatFormFieldModule } from '@angular/material/form-field';
import { MatSelectModule } from '@angular/material/select';
import { MatTooltip } from '@angular/material/tooltip';
import { RouterLink } from '@angular/router';
import { TranslatePipe } from '@ngx-translate/core';
import { Agents, deviceLabel } from '../../core/agents';
import { Api } from '../../core/api';
import { boardTempLevel, boardTitle, fmtBoardTempShort } from '../../core/board';
import { Language } from '../../core/language';
import { AgentDBStats, AgentSummaryWithDeviceName, TelemetrySnapshot } from '../../core/types';
import {
  Badge,
  BadgeStatus,
  Cell,
  Empty,
  Icon,
  KwPipe,
  NumPipe,
  PageHeader,
  PctPipe,
  Table,
  TableColumn,
  Time,
} from '../../kit';

interface MonthOption {
  from: string;
  to: string;
  label: string;
}

type Flow = 'stale' | 'discharge' | 'charge' | 'idle';

interface BatteryView {
  name: string;
  soc: number;
  flow: Flow;
  power: number;
}

interface DeviceView {
  id: string;
  label: string;
  env: string;
  online: boolean;
  lastSeen: string;
  board: { temp: string; level: BadgeStatus; title: string; underVoltage: boolean } | null;
  batteries: BatteryView[];
}

const FLOW_STATUS: Record<Flow, BadgeStatus> = {
  stale: 'offline',
  discharge: 'discharge',
  charge: 'charge',
  idle: 'offline',
};

/** isLive is false while the agent resends its last reading of an unreachable battery. */
function isLive(t: TelemetrySnapshot): boolean {
  return t.status === 'Connected';
}

/**
 * batteryView answers what a battery is doing now. A device we have not heard
 * from is repeating its last report, so its flow is not claimed as current.
 */
function batteryView(t: TelemetrySnapshot, agentOnline: boolean): BatteryView {
  const stale = !agentOnline || !isLive(t);
  const flow: Flow = stale
    ? 'stale'
    : t.battery_discharging
      ? 'discharge'
      : t.battery_charging
        ? 'charge'
        : 'idle';
  return {
    name: t.name,
    soc: Math.max(0, Math.min(100, t.usoc)),
    flow,
    power: stale ? 0 : Math.abs(t.pac_total_w),
  };
}

@Component({
  selector: 'gk-overview',
  imports: [
    RouterLink,
    TranslatePipe,
    MatFormFieldModule,
    MatSelectModule,
    MatTooltip,
    PageHeader,
    Badge,
    Empty,
    Icon,
    Table,
    Cell,
    Time,
    KwPipe,
      PctPipe,
    NumPipe,
  ],
  changeDetection: ChangeDetectionStrategy.OnPush,
  templateUrl: './overview.html',
  styleUrl: './overview.css',
})
export class OverviewPage {
  private readonly agents = inject(Agents);
  private readonly api = inject(Api);
  private readonly language = inject(Language);

  protected readonly flowStatus = FLOW_STATUS;

  protected readonly devices = computed<DeviceView[]>(() =>
    this.agents.list().map((a) => this.deviceView(a)),
  );

  /** The current month and the eleven before it, newest first, on local month boundaries. */
  protected readonly months = computed<MonthOption[]>(() => {
    const locale = this.language.locale();
    const now = new Date();
    return Array.from({ length: 12 }, (_, i) => {
      const start = new Date(now.getFullYear(), now.getMonth() - i, 1);
      const end = new Date(now.getFullYear(), now.getMonth() - i + 1, 1);
      return {
        from: start.toISOString(),
        to: end.toISOString(),
        label: start.toLocaleDateString(locale, { month: 'long', year: 'numeric' }),
      };
    });
  });

  protected readonly monthIdx = signal(0);
  protected readonly stats = signal<AgentDBStats[]>([]);
  protected readonly statsLoading = signal(false);

  protected readonly columns = computed<TableColumn[]>(() => {
    const t = (k: string) => this.language.t(k);
    return [
      { key: 'device', label: t('overview.summary.device') },
      { key: 'total_sessions', label: t('overview.summary.sessions'), numeric: true },
      { key: 'charge_sessions', label: t('overview.summary.charge'), numeric: true },
      { key: 'discharge_sessions', label: t('overview.summary.discharge'), numeric: true },
      { key: 'total_energy_wh', label: t('overview.summary.energy'), unit: 'kWh', numeric: true },
      { key: 'net_cost_eur', label: t('overview.summary.net'), unit: '€', numeric: true },
    ];
  });

  protected readonly trackStat = (row: AgentDBStats) => row.agent_id;

  constructor() {
    effect((onCleanup) => {
      const m = this.months()[this.monthIdx()];
      let stale = false;
      onCleanup(() => (stale = true));
      this.statsLoading.set(true);
      this.api
        .fetchDBStats({ from: m.from, to: m.to })
        .then((d) => !stale && this.stats.set(d.agents ?? []))
        .catch(() => !stale && this.stats.set([]))
        .finally(() => !stale && this.statsLoading.set(false));
    });
  }

  protected stat(row: unknown): AgentDBStats {
    return row as AgentDBStats;
  }

  protected label(agentId: string): string {
    return deviceLabel(this.agents.get(agentId), agentId);
  }

  protected kwh(wh: number): number {
    return wh / 1000;
  }

  private deviceView(a: AgentSummaryWithDeviceName): DeviceView {
    const online = a.connected !== false;
    const temp = a.board?.temp_c;
    return {
      id: a.agent.id,
      label: deviceLabel(a),
      env: a.agent.env,
      online,
      lastSeen: a.last_seen,
      board:
        online && a.board && temp !== undefined
          ? {
              temp: fmtBoardTempShort(temp),
              level: boardTempLevel(temp),
              title: boardTitle(a.board, (k, p) => this.language.t(k, p)),
              underVoltage: !!a.board.throttled?.under_voltage,
            }
          : null,
      batteries: Object.values(a.telemetry ?? {})
        .sort((x, y) => x.name.localeCompare(y.name))
        .map((t) => batteryView(t, online)),
    };
  }
}
