import { AgentBoardHealth } from './types';

/**
 * Temperature bands for a Raspberry Pi SoC. The firmware throttles the CPU at
 * 80 °C, so that is the fault line; 70 °C leaves time to notice a cabinet that
 * is heating up before performance suffers.
 */
const boardTempWarnC = 70;
const boardTempFaultC = 80;

export type BoardLevel = 'ok' | 'warning' | 'fault';

export function boardTempLevel(tempC: number): BoardLevel {
  if (tempC >= boardTempFaultC) return 'fault';
  if (tempC >= boardTempWarnC) return 'warning';
  return 'ok';
}

export function fmtBoardTemp(tempC: number): string {
  return `${tempC.toFixed(1)} °C`;
}

/** fmtBoardTempShort rounds to whole degrees for glanceable places. */
export function fmtBoardTempShort(tempC: number): string {
  return `${Math.round(tempC)} °C`;
}

type T = (key: string, params?: Record<string, unknown>) => string;

// Condition names are i18n keys under board.*.

/** activeConditions lists the throttling flags that are set right now. */
export function activeConditions(board: AgentBoardHealth): string[] {
  const t = board.throttled;
  if (!t) return [];
  return [
    t.under_voltage && 'board.underVoltage',
    t.throttled && 'board.throttled',
    t.freq_capped && 'board.freqCapped',
    t.soft_temp_limit && 'board.softTempLimit',
  ].filter((c): c is string => Boolean(c));
}

/**
 * pastConditions lists the conditions that happened since boot but are not
 * active now: the explanation for an earlier slowdown or reboot, not an alarm.
 */
export function pastConditions(board: AgentBoardHealth): string[] {
  const t = board.throttled;
  if (!t) return [];
  return [
    t.under_voltage_occurred && !t.under_voltage && 'board.underVoltage',
    t.throttled_occurred && !t.throttled && 'board.throttled',
  ].filter((c): c is string => Boolean(c));
}

function sinceBootConditions(board: AgentBoardHealth): string[] {
  const t = board.throttled;
  if (!t) return [];
  return [
    t.under_voltage_occurred && 'board.underVoltage',
    t.throttled_occurred && 'board.throttled',
    t.freq_capped_occurred && 'board.freqCapped',
    t.soft_temp_limit_occurred && 'board.softTempLimit',
  ].filter((c): c is string => Boolean(c));
}

/**
 * boardTitle spells out the throttling flags for a tooltip. Active conditions
 * come first; ones that only happened since boot follow, as they explain an
 * earlier slowdown but need no action now.
 */
export function boardTitle(board: AgentBoardHealth, t: T): string {
  const parts: string[] = [];
  if (board.temp_c !== undefined) {
    parts.push(t('board.socTemp', { temp: fmtBoardTemp(board.temp_c) }));
  }
  if (board.throttled) {
    const now = activeConditions(board).map((k) => t(k));
    const since = sinceBootConditions(board).map((k) => t(k));
    parts.push(now.length ? t('board.now', { list: now.join(', ') }) : t('board.noThrottling'));
    if (since.length) parts.push(t('board.sinceBoot', { list: since.join(', ') }));
  }
  return parts.join(' · ');
}
