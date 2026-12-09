import {
  ChangeDetectionStrategy,
  Component,
  Directive,
  TemplateRef,
  computed,
  contentChildren,
  inject,
  input,
  linkedSignal,
  output,
} from '@angular/core';
import { NgTemplateOutlet } from '@angular/common';
import { GK_LABELS } from './locale';
import { Empty } from './empty';
import { Icon } from './icon';

export interface TableColumn {
  key: string;
  label: string;
  /** Unit shown in the header ("Energy, kWh"), never in the cells. */
  unit?: string;
  /** Numbers align right and render in mono. */
  numeric?: boolean;
  width?: string;
  /** Hidden from the mobile card. */
  hideOnMobile?: boolean;
}

/** Cell provides the template for one column: `<ng-template gkCell="energy" let-row>`. */
@Directive({ selector: 'ng-template[gkCell]' })
export class Cell {
  // Rows are typed by the caller's column template, not by the directive.
  // eslint-disable-next-line @typescript-eslint/no-explicit-any
  static ngTemplateContextGuard(_dir: Cell, ctx: unknown): ctx is { $implicit: any } {
    return true;
  }

  readonly key = input.required<string>({ alias: 'gkCell' });
  readonly template = inject<TemplateRef<{ $implicit: unknown }>>(TemplateRef);
}

/**
 * Table is the one data table: 40 px rows (32 compact), sticky header, numbers
 * right-aligned with units in the header, clickable rows, 50 rows a page, cards
 * on mobile. Paging is local unless `total` is set, in which case `rows` is the
 * current page and `pageChange` asks the caller for another one.
 */
@Component({
  selector: 'gk-table',
  imports: [NgTemplateOutlet, Empty, Icon],
  changeDetection: ChangeDetectionStrategy.OnPush,
  host: { '[class.compact]': 'compact()', '[class.clickable]': 'clickable()' },
  templateUrl: './table.html',
  styleUrl: './table.css',
})
export class Table<T> {
  readonly rows = input.required<readonly T[]>();
  readonly columns = input.required<readonly TableColumn[]>();
  readonly trackBy = input<(row: T, index: number) => unknown>((_, i) => i);
  readonly compact = input(false);
  readonly clickable = input(false);
  readonly pageSize = input(50);
  /** Server-side paging: total rows across all pages. */
  readonly total = input<number>();
  readonly page = input(0);
  readonly emptyText = input<string>();
  readonly loading = input(false);
  readonly rowClass = input<(row: T) => string>(() => '');

  readonly rowClick = output<T>();
  readonly pageChange = output<number>();

  private readonly labels = inject(GK_LABELS);
  private readonly cells = contentChildren(Cell);

  protected readonly cellMap = computed(() => {
    const m = new Map<string, TemplateRef<{ $implicit: unknown }>>();
    for (const c of this.cells()) m.set(c.key(), c.template);
    return m;
  });

  protected readonly localPage = linkedSignal(() => {
    this.rows();
    return this.page();
  });

  protected readonly count = computed(() => this.total() ?? this.rows().length);
  protected readonly pages = computed(() => Math.max(1, Math.ceil(this.count() / this.pageSize())));

  protected readonly visible = computed(() => {
    if (this.total() !== undefined) return this.rows();
    const start = this.localPage() * this.pageSize();
    return this.rows().slice(start, start + this.pageSize());
  });

  protected readonly rangeText = computed(() => {
    const from = this.count() === 0 ? 0 : this.localPage() * this.pageSize() + 1;
    const to = Math.min(this.count(), (this.localPage() + 1) * this.pageSize());
    return this.labels()
      .range.replace('{from}', String(from))
      .replace('{to}', String(to))
      .replace('{total}', String(this.count()));
  });

  protected readonly emptyLabel = computed(() => this.emptyText() ?? this.labels().empty);
  protected readonly prevLabel = computed(() => this.labels().previous);
  protected readonly nextLabel = computed(() => this.labels().next);

  protected header(c: TableColumn): string {
    return c.unit ? `${c.label}, ${c.unit}` : c.label;
  }

  protected value(row: T, key: string): unknown {
    const v = (row as Record<string, unknown>)[key];
    return v === null || v === undefined || v === '' ? '—' : v;
  }

  protected go(delta: number): void {
    const next = Math.min(this.pages() - 1, Math.max(0, this.localPage() + delta));
    if (next === this.localPage()) return;
    this.localPage.set(next);
    this.pageChange.emit(next);
  }

  protected click(row: T): void {
    if (this.clickable()) this.rowClick.emit(row);
  }
}
