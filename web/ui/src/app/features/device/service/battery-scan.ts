import { ChangeDetectionStrategy, Component, computed, inject, signal } from '@angular/core';
import { FormsModule } from '@angular/forms';
import { MatButtonModule } from '@angular/material/button';
import { MatFormFieldModule } from '@angular/material/form-field';
import { MatInputModule } from '@angular/material/input';
import { MatSelectModule } from '@angular/material/select';
import { TranslatePipe } from '@ngx-translate/core';
import { Api } from '../../../core/api';
import { Notify } from '../../../core/notify';
import { BatteryScanEntry, BatteryScanResult } from '../../../core/types';
import { Badge, Cell, GK_LOCALE, Icon, Table, TableColumn, fmtNumber } from '../../../kit';
import { Language } from '../../../core/language';
import { DeviceContext } from '../device-context';

/**
 * configuredHost pulls the host out of the battery's configured URL. Comparing
 * by substring would be wrong: a configured 192.168.68.142 "contains" a found
 * 192.168.68.14.
 */
function configuredHost(url?: string): string {
  if (!url) return '';
  try {
    return new URL(url.includes('://') ? url : `http://${url}`).hostname;
  } catch {
    return '';
  }
}

/**
 * BatteryScan asks the agent to sweep its subnet for the battery. It tells a
 * battery that took a new DHCP lease from one that is off the air: only the
 * device has a route to the battery's network. Read-only on the battery. An
 * empty range means the /24 around the configured address.
 */
@Component({
  selector: 'gk-battery-scan',
  imports: [
    FormsModule,
    MatButtonModule,
    MatFormFieldModule,
    MatInputModule,
    MatSelectModule,
    TranslatePipe,
    Badge,
    Icon,
    Table,
    Cell,
  ],
  changeDetection: ChangeDetectionStrategy.OnPush,
  templateUrl: './battery-scan.html',
  styleUrl: './battery-scan.css',
})
export class BatteryScan {
  protected readonly ctx = inject(DeviceContext);
  private readonly api = inject(Api);
  private readonly notify = inject(Notify);
  private readonly language = inject(Language);
  private readonly locale = inject(GK_LOCALE);

  protected readonly battery = signal('');
  protected readonly range = signal('');
  protected readonly busy = signal(false);
  protected readonly result = signal<BatteryScanResult | null>(null);
  protected readonly error = signal<string | null>(null);

  protected readonly disabled = computed(
    () => this.ctx.readonly() || !this.ctx.online() || this.busy(),
  );

  /** The found battery first: on a /24 the rest is whatever runs a web server. */
  protected readonly entries = computed(() => {
    const r = this.result();
    return r ? [...r.results].sort((a, b) => Number(b.battery) - Number(a.battery)) : [];
  });
  protected readonly knownHost = computed(() => configuredHost(this.result()?.configured_url));
  protected readonly movedTo = computed(() =>
    this.result()?.results.find((r) => r.battery && r.address !== this.knownHost()),
  );

  protected readonly summary = computed(() => {
    const r = this.result();
    if (!r) return {};
    return {
      battery: r.battery,
      scanned: r.scanned,
      range: r.range,
      port: r.port,
      responded: r.responded,
      seconds: fmtNumber(this.locale(), r.elapsed_ms / 1000, 1),
    };
  });

  protected readonly columns = computed<TableColumn[]>(() => [
    { key: 'address', label: this.language.t('service.scan.address') },
    { key: 'response', label: this.language.t('service.scan.response') },
    { key: 'latency', label: this.language.t('service.scan.latency'), unit: 'ms', numeric: true, hideOnMobile: true },
  ]);

  protected readonly trackAddress = (row: BatteryScanEntry) => row.address;

  protected async scan(): Promise<void> {
    const id = this.ctx.agentId();
    if (!id) return;
    this.busy.set(true);
    this.error.set(null);
    this.result.set(null);
    const names = this.ctx.batteryNames();
    const chosen = this.battery() || (names.length === 1 ? names[0] : '');
    const range = this.range().trim();
    try {
      this.result.set(
        await this.api.scanForBattery(id, {
          ...(chosen ? { battery: chosen } : {}),
          ...(range ? { range } : {}),
        }),
      );
    } catch (err) {
      this.error.set(this.notify.errorText(err));
    } finally {
      this.busy.set(false);
    }
  }
}
