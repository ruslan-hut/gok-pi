import { ChangeDetectionStrategy, Component, input, model } from '@angular/core';

export interface SegmentOption<T> {
  value: T;
  label: string;
}

/** Segmented is the range/mode switch: one choice, all options visible. */
@Component({
  selector: 'gk-segmented',
  changeDetection: ChangeDetectionStrategy.OnPush,
  host: { role: 'radiogroup', '[attr.aria-label]': 'ariaLabel()' },
  template: `
    @for (o of options(); track o.value) {
      <button
        type="button"
        role="radio"
        [attr.aria-checked]="o.value === value()"
        [class.on]="o.value === value()"
        [disabled]="disabled()"
        (click)="value.set(o.value)"
      >
        {{ o.label }}
      </button>
    }
  `,
  styles: `
    :host {
      display: inline-flex;
      padding: 2px;
      gap: 2px;
      border: 1px solid var(--color-border);
      border-radius: var(--radius-sm);
      background: var(--color-surface-muted);
      max-width: 100%;
      overflow-x: auto;
    }
    button {
      height: 30px;
      padding: 0 12px;
      border: 0;
      border-radius: 3px;
      background: transparent;
      color: var(--color-text-secondary);
      font: var(--weight-medium) var(--text-md) / 1 var(--font-condensed);
      cursor: pointer;
      white-space: nowrap;
    }
    button:hover:not(:disabled) {
      color: var(--color-text);
    }
    button.on {
      background: var(--color-surface);
      color: var(--color-text);
      box-shadow: 0 0 0 1px var(--color-border);
    }
    button:disabled {
      cursor: default;
      opacity: 0.5;
    }
  `,
})
export class Segmented<T> {
  readonly options = input.required<readonly SegmentOption<T>[]>();
  readonly value = model<T>();
  readonly disabled = input(false);
  readonly ariaLabel = input<string>();
}
