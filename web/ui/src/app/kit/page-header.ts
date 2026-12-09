import { ChangeDetectionStrategy, Component, input } from '@angular/core';

/**
 * PageHeader is the H1 every page starts with: title, optional subtitle and
 * meta (badges) on the left, the page's main actions on the right.
 */
@Component({
  selector: 'gk-page-header',
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    <div class="title">
      <div class="h">
        <h1>{{ title() }}</h1>
        <ng-content select="[gkPageMeta]" />
      </div>
      @if (subtitle()) {
        <p class="sub">{{ subtitle() }}</p>
      }
      <ng-content select="[gkPageSub]" />
    </div>
    <div class="actions"><ng-content /></div>
  `,
  styles: `
    :host {
      display: flex;
      align-items: flex-start;
      justify-content: space-between;
      gap: var(--space-4);
      flex-wrap: wrap;
      margin-bottom: var(--space-5);
    }
    .title {
      min-width: 0;
    }
    .h {
      display: flex;
      align-items: center;
      gap: var(--space-3);
      flex-wrap: wrap;
    }
    .sub {
      margin-top: 4px;
      color: var(--color-text-secondary);
    }
    .actions {
      display: flex;
      align-items: center;
      gap: var(--space-2);
      flex-wrap: wrap;
    }
    .actions:empty {
      display: none;
    }
  `,
})
export class PageHeader {
  readonly title = input.required<string>();
  readonly subtitle = input<string>();
}
