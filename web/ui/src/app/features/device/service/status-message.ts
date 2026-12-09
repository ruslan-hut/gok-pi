import { ChangeDetectionStrategy, Component, computed, DestroyRef, effect, inject } from '@angular/core';
import { MatButtonModule } from '@angular/material/button';
import { TranslatePipe } from '@ngx-translate/core';
import { Agents } from '../../../core/agents';
import { Badge, Icon } from '../../../kit';
import { DeviceContext } from '../device-context';
import { CopyButton } from './copy-button';

/**
 * StatusMessage shows the last raw WebSocket frame about this device, pretty
 * printed. Freezing keeps one frame on screen while it is read or copied.
 */
@Component({
  selector: 'gk-status-message',
  imports: [MatButtonModule, TranslatePipe, Badge, Icon, CopyButton],
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    <section class="card card-flush">
      <div class="card-header">
        <div class="row">
          <h2 class="card-title">{{ 'service.status.title' | translate }}</h2>
          @if (agents.statusMessageFrozen()) {
            <gk-badge status="warning">{{ 'service.status.frozen' | translate }}</gk-badge>
          }
        </div>
        <div class="row">
          <button matButton="outlined" type="button" (click)="toggleFrozen()">
            <gk-icon [name]="agents.statusMessageFrozen() ? 'play_arrow' : 'pause'" [size]="18" />
            {{ (agents.statusMessageFrozen() ? 'service.status.resume' : 'service.status.freeze') | translate }}
          </button>
          <gk-copy-button [text]="formatted()" />
        </div>
      </div>
      <pre class="json mono">{{ formatted() || ('service.status.empty' | translate) }}</pre>
    </section>
  `,
  styles: `
    .json {
      margin: 0;
      padding: var(--space-3) var(--space-4);
      max-height: 420px;
      overflow: auto;
      font-size: var(--text-sm);
      line-height: 1.5;
      white-space: pre-wrap;
      overflow-wrap: anywhere;
      background: var(--color-surface-muted);
    }
  `,
})
export class StatusMessage {
  protected readonly agents = inject(Agents);
  private readonly ctx = inject(DeviceContext);

  constructor() {
    effect(() => this.agents.watchedAgentId.set(this.ctx.agentId() || undefined));
    inject(DestroyRef).onDestroy(() => this.agents.watchedAgentId.set(undefined));
  }

  protected readonly formatted = computed(() => {
    const raw = this.agents.lastStatusMessage();
    if (!raw) return '';
    try {
      return JSON.stringify(JSON.parse(raw), null, 2);
    } catch {
      return raw;
    }
  });

  protected toggleFrozen(): void {
    this.agents.statusMessageFrozen.update((v) => !v);
  }
}
