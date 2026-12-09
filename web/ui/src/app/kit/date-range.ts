import { ChangeDetectionStrategy, Component, computed, inject, input, model } from '@angular/core';
import { MatDatepickerModule } from '@angular/material/datepicker';
import { MatFormFieldModule } from '@angular/material/form-field';
import { GK_LABELS } from './locale';

/** toISODate renders a Date as the local calendar day, YYYY-MM-DD. */
export function toISODate(d: Date): string {
  const y = d.getFullYear();
  const m = String(d.getMonth() + 1).padStart(2, '0');
  const day = String(d.getDate()).padStart(2, '0');
  return `${y}-${m}-${day}`;
}

/** fromISODate parses YYYY-MM-DD as a local calendar day. */
export function fromISODate(s: string | null | undefined): Date | null {
  if (!s) return null;
  const [y, m, d] = s.split('-').map(Number);
  if (!y || !m || !d) return null;
  return new Date(y, m - 1, d);
}

/**
 * DateRange is the one date-range picker. Values are local calendar days as
 * YYYY-MM-DD strings, which is what every API in both systems takes.
 */
@Component({
  selector: 'gk-date-range',
  imports: [MatDatepickerModule, MatFormFieldModule],
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    <mat-form-field appearance="outline" subscriptSizing="dynamic">
      @if (label()) {
        <mat-label>{{ label() }}</mat-label>
      }
      <mat-date-range-input [rangePicker]="picker" [min]="minDate()" [max]="maxDate()">
        <input matStartDate [placeholder]="labels().start" [value]="startDate()" (dateChange)="setStart($event.value)" />
        <input matEndDate [placeholder]="labels().end" [value]="endDate()" (dateChange)="setEnd($event.value)" />
      </mat-date-range-input>
      <mat-datepicker-toggle matIconSuffix [for]="picker" />
      <mat-date-range-picker #picker />
    </mat-form-field>
  `,
  styles: `
    :host {
      display: inline-block;
      width: 260px;
      max-width: 100%;
    }
  `,
})
export class DateRange {
  readonly start = model<string>('');
  readonly end = model<string>('');
  readonly label = input<string>();
  readonly min = input<string>();
  readonly max = input<string>();

  protected readonly labels = inject(GK_LABELS);
  protected readonly startDate = computed(() => fromISODate(this.start()));
  protected readonly endDate = computed(() => fromISODate(this.end()));
  protected readonly minDate = computed(() => fromISODate(this.min()));
  protected readonly maxDate = computed(() => fromISODate(this.max()));

  protected setStart(d: Date | null): void {
    this.start.set(d ? toISODate(d) : '');
  }

  protected setEnd(d: Date | null): void {
    this.end.set(d ? toISODate(d) : '');
  }
}
