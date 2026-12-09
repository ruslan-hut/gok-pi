import { ChangeDetectionStrategy, Component, inject, input, signal } from '@angular/core';
import { FormsModule } from '@angular/forms';
import { MatButtonModule } from '@angular/material/button';
import { MatFormFieldModule } from '@angular/material/form-field';
import { MatInputModule } from '@angular/material/input';
import { MatSelectModule } from '@angular/material/select';
import { MatSlideToggleModule } from '@angular/material/slide-toggle';
import { MatTooltip } from '@angular/material/tooltip';
import { Router, RouterLink } from '@angular/router';
import { TranslatePipe } from '@ngx-translate/core';
import { ChargerLink, ChargerSession } from '../../../core/types';
import { Badge, Empty, Icon, Time } from '../../../kit';
import { ChargerLinksStore, matchesLink } from './charger-links-store';
import { num } from './config-model';

/**
 * Chargers edits this agent's links to evsys charging locations. A session at
 * a linked location makes the battery discharge, overriding schedules until the
 * session ends. Saved separately from the agent configuration.
 */
@Component({
  selector: 'gk-config-chargers',
  imports: [
    FormsModule,
    MatButtonModule,
    MatFormFieldModule,
    MatInputModule,
    MatSelectModule,
    MatSlideToggleModule,
    MatTooltip,
    RouterLink,
    TranslatePipe,
    Icon,
    Badge,
    Empty,
    Time,
  ],
  changeDetection: ChangeDetectionStrategy.OnPush,
  templateUrl: './chargers.html',
  styleUrls: ['./sections.css', './chargers.css'],
})
export class Chargers {
  readonly batteryNames = input<string[]>([]);
  readonly readonly = input(false);

  protected readonly store = inject(ChargerLinksStore);
  protected readonly returnUrl = inject(Router).url;
  /** Charge point IDs as typed; parsed on blur so separators are not swallowed. */
  protected readonly pointsDraft = signal<Record<number, string>>({});

  protected busy(): boolean {
    return this.readonly() || this.store.saving() || this.store.loading();
  }

  protected active(link: ChargerLink): number {
    return this.store.sessions().filter((s: ChargerSession) => matchesLink(s, link)).length;
  }

  protected points(i: number, link: ChargerLink): string {
    return this.pointsDraft()[i] ?? link.charge_point_ids.join(', ');
  }

  protected typePoints(i: number, value: string): void {
    this.pointsDraft.update((d) => ({ ...d, [i]: value }));
  }

  protected commitPoints(i: number, link: ChargerLink): void {
    const typed = this.pointsDraft()[i];
    this.pointsDraft.update((d) => {
      const next = { ...d };
      delete next[i];
      return next;
    });
    if (typed === undefined) return;
    const parsed = typed
      .split(',')
      .map((s) => s.trim())
      .filter(Boolean);
    if (parsed.join(' ') === link.charge_point_ids.join(' ')) return;
    this.store.update(i, { charge_point_ids: parsed });
  }

  protected setSoc(i: number, v: unknown): void {
    this.store.update(i, { soc_limit: Math.max(0, Math.min(100, num(v))) });
  }

  protected setDuration(i: number, v: unknown): void {
    this.store.update(i, { max_duration_min: Math.max(0, num(v)) });
  }

  protected add(): void {
    this.store.add(this.batteryNames()[0] ?? '');
  }

  protected remove(i: number): void {
    this.pointsDraft.set({});
    this.store.remove(i);
  }

  protected discard(): void {
    this.pointsDraft.set({});
    this.store.load();
  }

  protected readonly num = num;
}
