import { ChangeDetectionStrategy, Component, DestroyRef, effect, inject, input, signal } from '@angular/core';
import { MatTooltip } from '@angular/material/tooltip';

/**
 * Metric is one live reading: label, value, an optional dimmer qualifier (a
 * flow direction) and a hint on the label. The value flashes briefly when it
 * changes, so the only motion on the screen means new telemetry arrived.
 */
@Component({
  selector: 'gk-metric',
  imports: [MatTooltip],
  changeDetection: ChangeDetectionStrategy.OnPush,
  host: { class: 'kv' },
  template: `
    <span class="k" [matTooltip]="hint() ?? ''" [class.hinted]="!!hint()">{{ label() }}</span>
    <span class="v" [class.changed]="changed()">
      {{ value() }}
      @if (qualifier()) {
        <span class="q">{{ qualifier() }}</span>
      }
    </span>
  `,
  styles: `
    .hinted {
      text-decoration: underline dotted;
      text-underline-offset: 3px;
      cursor: help;
    }
    .v {
      font-size: var(--text-lg);
      border-radius: var(--radius-sm);
      transition: background-color 0.6s;
    }
    .v.changed {
      background: var(--color-primary-soft);
      transition: none;
    }
    .q {
      font-family: var(--font-sans);
      font-size: var(--text-sm);
      color: var(--color-text-muted);
    }
  `,
})
export class Metric {
  readonly label = input.required<string>();
  readonly value = input.required<string>();
  readonly hint = input<string>();
  readonly qualifier = input<string>();

  protected readonly changed = signal(false);

  constructor() {
    let previous: string | undefined;
    let timer: ReturnType<typeof setTimeout> | undefined;
    effect(() => {
      const v = this.value();
      if (previous !== undefined && previous !== v) {
        this.changed.set(true);
        clearTimeout(timer);
        timer = setTimeout(() => this.changed.set(false), 700);
      }
      previous = v;
    });
    inject(DestroyRef).onDestroy(() => clearTimeout(timer));
  }
}
