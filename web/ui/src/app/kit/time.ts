import { ChangeDetectionStrategy, Component, computed, inject, input } from '@angular/core';
import { MatTooltip } from '@angular/material/tooltip';
import { GK_LABELS, GK_LOCALE, Now } from './locale';
import { fmtDate, fmtRelative } from './format';

/** Time shows a relative time ("5 min ago") with the exact one in a tooltip. */
@Component({
  selector: 'gk-time',
  imports: [MatTooltip],
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `<time [attr.datetime]="iso()" [matTooltip]="exact()">{{ text() }}</time>`,
  styles: `
    time {
      white-space: nowrap;
      cursor: default;
    }
  `,
})
export class Time {
  readonly value = input<string | number | Date | null | undefined>();
  private readonly locale = inject(GK_LOCALE);
  private readonly labels = inject(GK_LABELS);
  private readonly clock = inject(Now);

  protected readonly iso = computed(() => {
    const v = this.value();
    if (v === null || v === undefined || v === '') return null;
    const d = new Date(v);
    return Number.isNaN(d.getTime()) ? null : d.toISOString();
  });
  protected readonly text = computed(() =>
    fmtRelative(this.locale(), this.value(), this.clock.now(), this.labels().justNow),
  );
  protected readonly exact = computed(() => fmtDate(this.locale(), this.value(), 'datetime'));
}
