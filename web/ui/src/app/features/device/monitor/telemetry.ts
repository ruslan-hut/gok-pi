import { TelemetrySnapshot } from '../../../core/types';

/** isLive is false while the agent resends its last reading of an unreachable battery. */
export function isLive(snapshot: { status?: string }): boolean {
  return snapshot.status === 'Connected';
}

/** pacDirection names the flow across the inverter: positive Pac leaves the battery. */
export function pacDirection(pacW: number): 'out' | 'in' | undefined {
  if (pacW > 0) return 'out';
  if (pacW < 0) return 'in';
  return undefined;
}

/** gridDirection names the flow at the grid connection; a value shown as zero has none. */
export function gridDirection(feedInW: number): 'import' | 'export' | undefined {
  if (Math.abs(feedInW) < 50) return undefined;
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
