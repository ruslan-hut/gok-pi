import { ChangeDetectionStrategy, Component, computed, input, output } from '@angular/core';
import { FormsModule } from '@angular/forms';
import { MatAutocompleteModule } from '@angular/material/autocomplete';
import { MatFormFieldModule } from '@angular/material/form-field';
import { MatInputModule } from '@angular/material/input';
import { MatSelectModule } from '@angular/material/select';
import { TranslatePipe } from '@ngx-translate/core';
import { AgentConfig, AgentSummaryWithDeviceName } from '../../../core/types';
import { ENVS } from './config-model';

const ZONES: readonly string[] = (() => {
  const intl = Intl as unknown as { supportedValuesOf?: (k: string) => string[] };
  return intl.supportedValuesOf ? intl.supportedValuesOf('timeZone') : ['UTC', 'Europe/Madrid'];
})();

/** DeviceSettings edits the device name, log level and timezone. */
@Component({
  selector: 'gk-config-device',
  imports: [FormsModule, MatAutocompleteModule, MatFormFieldModule, MatInputModule, MatSelectModule, TranslatePipe],
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    <div>
      <h2>{{ 'configure.sections.device' | translate }}</h2>
      <p class="intro">{{ 'configure.device.intro' | translate }}</p>
    </div>
    <div class="card">
      <div class="form-grid">
        <mat-form-field>
          <mat-label>{{ 'configure.device.name' | translate }}</mat-label>
          <input matInput [disabled]="disabled()" [placeholder]="'configure.device.namePlaceholder' | translate"
            [ngModel]="config().device_name ?? ''" (ngModelChange)="patch({ device_name: $event })" />
        </mat-form-field>
        <mat-form-field>
          <mat-label>{{ 'configure.device.env' | translate }}</mat-label>
          <mat-select [disabled]="disabled()" [value]="config().env ?? agent()?.agent?.env ?? ''" (valueChange)="patch({ env: $event })">
            <mat-option value="">{{ 'configure.device.envSelect' | translate }}</mat-option>
            @for (e of envs; track e) {
              <mat-option [value]="e">{{ e }}</mat-option>
            }
          </mat-select>
          <mat-hint>{{ 'configure.device.envHelp' | translate }}</mat-hint>
        </mat-form-field>
        <mat-form-field>
          <mat-label>{{ 'configure.device.timezone' | translate }}</mat-label>
          <input matInput placeholder="UTC" [disabled]="disabled()" [matAutocomplete]="tz"
            [ngModel]="config().timezone ?? ''" (ngModelChange)="patch({ timezone: $event })" />
          <mat-autocomplete #tz="matAutocomplete" (optionSelected)="patch({ timezone: $event.option.value })">
            @for (z of zones(); track z) {
              <mat-option [value]="z">{{ z }}</mat-option>
            }
          </mat-autocomplete>
          <mat-hint>{{ 'configure.device.timezoneHelp' | translate }}</mat-hint>
        </mat-form-field>
      </div>
    </div>
    @if (agent(); as a) {
      <div class="card">
        <div class="kv-grid">
          <div class="kv"><span class="k">{{ 'configure.deviceId' | translate }}</span><span class="v small">{{ a.agent.id }}</span></div>
          <div class="kv"><span class="k">{{ 'configure.device.hostname' | translate }}</span><span class="v small">{{ a.agent.hostname || '—' }}</span></div>
          <div class="kv"><span class="k">{{ 'configure.version' | translate }}</span><span class="v small">{{ a.agent.version || '—' }}</span></div>
          <div class="kv"><span class="k">{{ 'configure.device.agentEnv' | translate }}</span><span class="v small">{{ a.agent.env || '—' }}</span></div>
          <div class="kv"><span class="k">{{ 'configure.revision' | translate }}</span><span class="v small">{{ config().revision }}</span></div>
        </div>
      </div>
    }
  `,
  styleUrl: './sections.css',
  styles: `
    .v.small {
      font-size: var(--text-base);
      overflow-wrap: anywhere;
      white-space: normal;
    }
    .form-grid {
      row-gap: var(--space-4);
    }
  `,
})
export class DeviceSettings {
  readonly config = input.required<AgentConfig>();
  readonly agent = input<AgentSummaryWithDeviceName>();
  readonly disabled = input(false);
  readonly configChange = output<AgentConfig>();

  protected readonly envs = ENVS;
  protected readonly zones = computed(() => {
    const q = (this.config().timezone ?? '').toLowerCase();
    const list = q ? ZONES.filter((z) => z.toLowerCase().includes(q)) : ZONES;
    return list.slice(0, 50);
  });

  protected patch(patch: Partial<AgentConfig>): void {
    this.configChange.emit({ ...this.config(), ...patch });
  }
}
