import { ChangeDetectionStrategy, Component, input } from '@angular/core';
import { Icon } from './icon';

/** Empty is the one empty state: icon, a line of text, optional actions. */
@Component({
  selector: 'gk-empty',
  imports: [Icon],
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    <gk-icon [name]="icon()" [size]="28" />
    @if (title()) {
      <div class="t">{{ title() }}</div>
    }
    <div class="d"><ng-content /></div>
  `,
  styles: `
    :host {
      display: flex;
      flex-direction: column;
      align-items: center;
      gap: var(--space-2);
      padding: var(--space-8) var(--space-4);
      text-align: center;
      color: var(--color-text-muted);
    }
    .t {
      color: var(--color-text);
      font-weight: var(--weight-medium);
    }
    .d:empty {
      display: none;
    }
  `,
})
export class Empty {
  readonly icon = input('search_off');
  readonly title = input<string>();
}
