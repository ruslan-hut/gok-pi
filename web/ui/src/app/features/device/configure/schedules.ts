import { ChangeDetectionStrategy, Component, computed, inject, input, output, signal } from '@angular/core';
import { FormsModule } from '@angular/forms';
import { MatButtonModule } from '@angular/material/button';
import { MatFormFieldModule } from '@angular/material/form-field';
import { MatInputModule } from '@angular/material/input';
import { MatSelectModule } from '@angular/material/select';
import { MatSlideToggleModule } from '@angular/material/slide-toggle';
import { MatTooltip } from '@angular/material/tooltip';
import { TranslatePipe } from '@ngx-translate/core';
import { Language } from '../../../core/language';
import { AgentConfig, ScheduleConfig } from '../../../core/types';
import { Badge, Cell, DatePipe, Icon, Table, TableColumn } from '../../../kit';
import { newSchedule, num } from './config-model';

interface Row {
  s: ScheduleConfig;
  i: number;
}

/**
 * Schedules lists every window in one table: enable, run-once and the reached
 * goal with its reset are in the row; clicking a row opens its editor above.
 */
@Component({
  selector: 'gk-config-schedules',
  imports: [
    FormsModule,
    MatButtonModule,
    MatFormFieldModule,
    MatInputModule,
    MatSelectModule,
    MatSlideToggleModule,
    MatTooltip,
    TranslatePipe,
    Icon,
    Badge,
    Table,
    Cell,
    DatePipe,
  ],
  changeDetection: ChangeDetectionStrategy.OnPush,
  templateUrl: './schedules.html',
  styleUrls: ['./sections.css', './schedules.css'],
})
export class Schedules {
  readonly config = input.required<AgentConfig>();
  readonly disabled = input(false);
  readonly readonly = input(false);
  readonly online = input(false);
  /** Schedule name → time its run-once goal was reached, from the agent summary. */
  readonly goals = input<Record<string, string>>({});
  readonly configChange = output<AgentConfig>();
  readonly resetGoal = output<string>();

  private readonly language = inject(Language);
  protected readonly selected = signal<number | null>(null);
  protected readonly num = num;

  protected readonly rows = computed<Row[]>(() => this.config().schedules.map((s, i) => ({ s, i })));
  protected readonly batteryNames = computed(() => this.config().batteries.map((b) => b.name));
  protected readonly editing = computed(() => {
    const i = this.selected();
    return i === null ? null : (this.config().schedules[i] ?? null);
  });

  protected readonly columns = computed<TableColumn[]>(() => {
    const t = (k: string) => this.language.t(k);
    return [
      { key: 'name', label: t('configure.schedules.name') },
      { key: 'type', label: t('configure.schedules.type') },
      { key: 'battery', label: t('configure.schedules.battery') },
      { key: 'window', label: t('configure.schedules.window') },
      { key: 'power', label: t('configure.schedules.power'), unit: 'W', numeric: true },
      { key: 'soc', label: t('configure.schedules.soc'), unit: '%', numeric: true },
      { key: 'enabled', label: t('common.enabled') },
      { key: 'once', label: t('configure.schedules.runOnce') },
      { key: 'goal', label: t('configure.schedules.goal') },
      { key: 'actions', label: '', hideOnMobile: this.readonly() },
    ];
  });

  protected readonly trackRow = (r: Row) => r.i;
  protected readonly rowClass = (r: Row) => (r.i === this.selected() ? 'selected' : '');

  protected goalAt(s: ScheduleConfig): string | undefined {
    return s.run_once && s.name ? this.goals()[s.name] : undefined;
  }

  protected patch(index: number, patch: Partial<ScheduleConfig>): void {
    const cfg = this.config();
    const schedules = cfg.schedules.map((s, i) => (i === index ? { ...s, ...patch } : s));
    this.configChange.emit({ ...cfg, schedules });
  }

  protected add(): void {
    const cfg = this.config();
    this.configChange.emit({ ...cfg, schedules: [...cfg.schedules, newSchedule()] });
    this.selected.set(cfg.schedules.length);
  }

  protected remove(index: number): void {
    const cfg = this.config();
    this.configChange.emit({ ...cfg, schedules: cfg.schedules.filter((_, i) => i !== index) });
    const sel = this.selected();
    if (sel === index) this.selected.set(null);
    else if (sel !== null && sel > index) this.selected.set(sel - 1);
  }

  protected select(r: Row): void {
    this.selected.set(this.selected() === r.i ? null : r.i);
  }
}
