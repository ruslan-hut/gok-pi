import { ChangeDetectionStrategy, Component, input, output } from '@angular/core';
import { FormsModule } from '@angular/forms';
import { MatButtonModule } from '@angular/material/button';
import { MatFormFieldModule } from '@angular/material/form-field';
import { MatInputModule } from '@angular/material/input';
import { MatSelectModule } from '@angular/material/select';
import { MatSlideToggleModule } from '@angular/material/slide-toggle';
import { MatTooltip } from '@angular/material/tooltip';
import { TranslatePipe } from '@ngx-translate/core';
import { AgentConfig, BatteryConfig, TOKEN_MASK } from '../../../core/types';
import { Empty, Icon } from '../../../kit';
import { DRIVERS, RowKeys, newBattery, num } from './config-model';

/** Batteries edits the batteries the agent polls and controls, all fields open. */
@Component({
  selector: 'gk-config-batteries',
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
    Empty,
  ],
  changeDetection: ChangeDetectionStrategy.OnPush,
  templateUrl: './batteries.html',
  styleUrl: './sections.css',
})
export class Batteries {
  readonly config = input.required<AgentConfig>();
  readonly disabled = input(false);
  readonly readonly = input(false);
  readonly configChange = output<AgentConfig>();

  protected readonly drivers = DRIVERS;
  protected readonly mask = TOKEN_MASK;
  protected readonly num = num;
  private readonly keys = new RowKeys();

  protected rowKey(index: number): number {
    return this.keys.at(index, this.config().batteries.length);
  }

  protected patch(index: number, patch: Partial<BatteryConfig>): void {
    const cfg = this.config();
    const batteries = cfg.batteries.map((b, i) => (i === index ? { ...b, ...patch } : b));
    this.configChange.emit({ ...cfg, batteries });
  }

  /** Zero means "not set" for the default limits, as the old form stored it. */
  protected optional(v: unknown): number | undefined {
    return num(v) || undefined;
  }

  protected add(): void {
    const cfg = this.config();
    this.configChange.emit({ ...cfg, batteries: [...cfg.batteries, newBattery()] });
  }

  protected remove(index: number): void {
    const cfg = this.config();
    this.keys.remove(index);
    this.configChange.emit({ ...cfg, batteries: cfg.batteries.filter((_, i) => i !== index) });
  }
}
