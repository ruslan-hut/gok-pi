import { ChangeDetectionStrategy, Component, input } from '@angular/core';

/** BadgeStatus is the one status palette; energy kinds share the flow colors. */
export type BadgeStatus =
  | 'ok'
  | 'active'
  | 'warning'
  | 'fault'
  | 'offline'
  | 'charge'
  | 'discharge'
  | 'grid'
  | 'pv';

@Component({
  selector: 'gk-badge',
  changeDetection: ChangeDetectionStrategy.OnPush,
  host: { '[class]': '"gk-badge " + status()' },
  template: `@if (dot()) {<span class="dot"></span>}<ng-content />`,
  styles: `
    :host {
      display: inline-flex;
      align-items: center;
      gap: 6px;
      height: 22px;
      padding: 0 8px;
      border-radius: var(--radius-sm);
      font-size: var(--text-sm);
      font-weight: var(--weight-medium);
      white-space: nowrap;
      line-height: 1;
      color: var(--c);
      background: var(--bg);
    }
    .dot {
      width: 6px;
      height: 6px;
      border-radius: 50%;
      background: currentColor;
    }
    :host(.ok) { --c: var(--status-ok); --bg: var(--status-ok-bg); }
    :host(.active) { --c: var(--status-active); --bg: var(--status-active-bg); }
    :host(.warning) { --c: var(--status-warning); --bg: var(--status-warning-bg); }
    :host(.fault) { --c: var(--status-fault); --bg: var(--status-fault-bg); }
    :host(.offline) { --c: var(--status-offline); --bg: var(--status-offline-bg); }
    :host(.charge) { --c: var(--energy-charge); --bg: color-mix(in srgb, var(--energy-charge) 14%, transparent); }
    :host(.discharge) { --c: var(--energy-discharge); --bg: color-mix(in srgb, var(--energy-discharge) 14%, transparent); }
    :host(.grid) { --c: var(--energy-grid); --bg: color-mix(in srgb, var(--energy-grid) 14%, transparent); }
    :host(.pv) { --c: var(--energy-pv); --bg: color-mix(in srgb, var(--energy-pv) 16%, transparent); }
  `,
})
export class Badge {
  readonly status = input<BadgeStatus>('offline');
  readonly dot = input(false);
}
