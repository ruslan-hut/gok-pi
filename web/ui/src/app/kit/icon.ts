import { ChangeDetectionStrategy, Component, computed, input } from '@angular/core';

/**
 * Icon renders a Material Symbol from the icons.svg sprite. Names must be in
 * scripts/icons.txt (run `npm run icons` after adding one).
 */
@Component({
  selector: 'gk-icon',
  changeDetection: ChangeDetectionStrategy.OnPush,
  host: {
    class: 'gk-icon',
    'aria-hidden': 'true',
    '[style.width.px]': 'size()',
    '[style.height.px]': 'size()',
  },
  template: `<svg viewBox="0 -960 960 960" [attr.width]="size()" [attr.height]="size()"><use [attr.href]="href()" /></svg>`,
  styles: `
    :host {
      display: inline-flex;
      flex: none;
      vertical-align: middle;
    }
    svg {
      fill: currentColor;
    }
  `,
})
export class Icon {
  readonly name = input.required<string>();
  readonly size = input(20);
  protected readonly href = computed(() => `icons.svg#${this.name()}`);
}
