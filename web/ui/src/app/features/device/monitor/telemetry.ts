import { TelemetrySnapshot } from '../../../core/types';

/** isLive is false while the agent resends its last reading of an unreachable battery. */
export function isLive(snapshot: { status?: string }): boolean {
  return snapshot.status === 'Connected';
}

/** flowThresholdW: below it a power reads 0,0 kW, so it shows no direction. */
const flowThresholdW = 50;

/** pacDirection names the flow across the inverter: positive Pac leaves the battery. */
export function pacDirection(pacW: number): 'out' | 'in' | undefined {
  if (Math.abs(pacW) < flowThresholdW) return undefined;
  return pacW > 0 ? 'out' : 'in';
}

/** Flow is a direction shown as a triangle: export (up, green) leaves the
 * battery or the site, import (down, red) comes in. */
export type Flow = 'export' | 'import';

/** pacFlow is the inverter flow as a triangle: out of the battery is export. */
export function pacFlow(pacW: number): Flow | undefined {
  const d = pacDirection(pacW);
  return d === 'out' ? 'export' : d === 'in' ? 'import' : undefined;
}

/** gridDirection names the flow at the grid connection; a value shown as zero has none. */
export function gridDirection(feedInW: number): 'import' | 'export' | undefined {
  if (Math.abs(feedInW) < flowThresholdW) return undefined;
  return feedInW < 0 ? 'import' : 'export';
}

/** operatingMode maps the vendor mode code to an i18n key suffix. */
export function operatingMode(mode: string | undefined | null): string {
  switch (mode) {
    case '1':
      return 'manual';
    case '2':
      return 'auto';
    case '10':
      return 'service';
    default:
      return mode ? 'other' : 'unknown';
  }
}

export type Snapshot = TelemetrySnapshot;
