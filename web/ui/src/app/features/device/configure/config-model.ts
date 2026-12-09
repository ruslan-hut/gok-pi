import { AgentConfig, BatteryConfig, EmailReportsConfig, ScheduleConfig } from '../../../core/types';

export type ConfigSection = 'batteries' | 'schedules' | 'chargers' | 'email' | 'device' | 'advanced';

export const SECTIONS: readonly { id: ConfigSection; icon: string }[] = [
  { id: 'batteries', icon: 'battery_full' },
  { id: 'schedules', icon: 'schedule' },
  { id: 'chargers', icon: 'ev_station' },
  { id: 'email', icon: 'mail' },
  { id: 'device', icon: 'settings' },
  { id: 'advanced', icon: 'code' },
];

/**
 * Driver options must match the names registered in battery/driver (backend).
 * `note` is an i18n key shown in brackets after the label.
 */
export const DRIVERS: readonly { value: string; label: string; note?: string }[] = [
  { value: 'sonnen', label: 'Sonnen' },
  { value: 'huawei', label: 'Huawei', note: 'configure.batteries.readOnlyDriver' },
];

export const ENVS = ['local', 'dev', 'prod'] as const;

export const DEFAULT_EMAIL: EmailReportsConfig = { enabled: false, recipients: [], send_hour: 7 };

export const EMAIL_RE = /^[^\s@]+@[^\s@]+\.[^\s@]+$/;

export function newBattery(): BatteryConfig {
  return { name: '', url: '', token: '', enabled: true, capacity_limit: 0 };
}

export function newSchedule(): ScheduleConfig {
  return {
    name: '',
    type: 'discharge',
    start_time: '00:00',
    stop_time: '23:59',
    battery_name: '',
    enabled: true,
    power_limit: 0,
    soc_limit: 0,
    run_once: false,
  };
}

/**
 * parseDraft reads the JSON draft into a full config, filling what the draft
 * leaves out from the stored config. Returns null for unparseable JSON so the
 * caller can keep showing the last valid state.
 */
export function parseDraft(draft: string, stored: AgentConfig | null, agentEnv?: string): AgentConfig | null {
  if (!draft) return stored;
  try {
    const p = JSON.parse(draft) as Partial<AgentConfig>;
    return {
      device_name: p.device_name ?? stored?.device_name ?? '',
      env: p.env ?? stored?.env ?? agentEnv ?? '',
      timezone: p.timezone ?? stored?.timezone ?? '',
      revision: p.revision ?? stored?.revision ?? 0,
      updated_at: stored?.updated_at ?? new Date().toISOString(),
      batteries: Array.isArray(p.batteries) ? p.batteries : [],
      schedules: Array.isArray(p.schedules) ? p.schedules : [],
      email_reports: p.email_reports ?? stored?.email_reports ?? null,
    };
  } catch {
    return null;
  }
}

/** num turns an input's value into a number, empty and invalid as 0. */
export function num(v: unknown): number {
  const n = Number(v);
  return Number.isFinite(n) ? n : 0;
}

/**
 * RowKeys gives the rows of an edited list stable track keys without putting
 * anything into the rows themselves, so the saved JSON stays as it was. Rows
 * added or dropped elsewhere (raw JSON, a remote update) are matched by
 * position at the end of the list.
 */
export class RowKeys {
  private ids: number[] = [];
  private next = 0;

  at(index: number, length: number): number {
    if (this.ids.length > length) this.ids.length = length;
    while (this.ids.length < length) this.ids.push(this.next++);
    return this.ids[index];
  }

  remove(index: number): void {
    this.ids.splice(index, 1);
  }

  reset(): void {
    this.ids = [];
  }
}
