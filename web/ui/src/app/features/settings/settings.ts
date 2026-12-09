import { ChangeDetectionStrategy, Component, computed, effect, inject, signal, untracked } from '@angular/core';
import { FormsModule } from '@angular/forms';
import { MatButtonModule } from '@angular/material/button';
import { MatFormFieldModule } from '@angular/material/form-field';
import { MatInputModule } from '@angular/material/input';
import { RouterLink } from '@angular/router';
import { TranslatePipe } from '@ngx-translate/core';
import { Api } from '../../core/api';
import { Auth } from '../../core/auth';
import { Notify } from '../../core/notify';
import { PriceLimits } from '../../core/types';
import { Icon, PageHeader } from '../../kit';

function field(v: number): string {
  return v > 0 ? String(v) : '';
}

function parse(v: string): number {
  const n = parseFloat(v);
  return Number.isFinite(n) && n > 0 ? n : 0;
}

/**
 * SettingsPage holds the settings that apply to every site. Today that is the
 * price limits the auto-scheduler filters its windows by; 0 means no limit.
 */
@Component({
  selector: 'gk-settings',
  imports: [
    TranslatePipe,
    FormsModule,
    RouterLink,
    MatButtonModule,
    MatFormFieldModule,
    MatInputModule,
    PageHeader,
    Icon,
  ],
  changeDetection: ChangeDetectionStrategy.OnPush,
  templateUrl: './settings.html',
  styleUrl: './settings.css',
})
export class SettingsPage {
  private readonly api = inject(Api);
  private readonly notify = inject(Notify);
  protected readonly auth = inject(Auth);

  protected readonly limits = signal<PriceLimits | null>(null);
  protected readonly loading = signal(false);
  protected readonly saving = signal(false);
  protected readonly error = signal<string | null>(null);

  protected readonly charge = signal('');
  protected readonly discharge = signal('');

  protected readonly dirty = computed(() => {
    const l = this.limits();
    if (!l) return false;
    return (
      parse(this.charge()) !== l.charge_limit_eur_mwh ||
      parse(this.discharge()) !== l.discharge_limit_eur_mwh
    );
  });

  constructor() {
    // The limits are served to a session only: load them on sign-in, drop them on sign-out.
    effect(() => {
      const signedIn = this.auth.loggedIn();
      untracked(() => {
        if (signedIn) {
          this.load();
        } else {
          this.limits.set(null);
          this.error.set(null);
        }
      });
    });
  }

  protected async load(): Promise<void> {
    this.loading.set(true);
    try {
      this.apply(await this.api.fetchPriceLimits());
      this.error.set(null);
    } catch (err) {
      if (this.auth.loggedIn()) this.error.set(this.notify.errorText(err));
    } finally {
      this.loading.set(false);
    }
  }

  protected reset(): void {
    const l = this.limits();
    if (l) this.apply(l);
  }

  protected async save(): Promise<void> {
    this.saving.set(true);
    this.error.set(null);
    try {
      const saved = await this.api.savePriceLimits({
        charge_limit_eur_mwh: parse(this.charge()),
        discharge_limit_eur_mwh: parse(this.discharge()),
      });
      this.apply(saved);
      this.notify.info('settings.limits.saved');
    } catch (err) {
      this.error.set(this.notify.errorText(err));
    } finally {
      this.saving.set(false);
    }
  }

  private apply(l: PriceLimits): void {
    this.limits.set(l);
    this.charge.set(field(l.charge_limit_eur_mwh));
    this.discharge.set(field(l.discharge_limit_eur_mwh));
  }
}
