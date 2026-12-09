import { ChangeDetectionStrategy, Component, computed, effect, inject, input } from '@angular/core';
import { MatTooltip } from '@angular/material/tooltip';
import { RouterLink, RouterLinkActive, RouterOutlet } from '@angular/router';
import { TranslatePipe } from '@ngx-translate/core';
import { boardTempLevel, boardTitle, fmtBoardTemp, pastConditions } from '../../core/board';
import { Language } from '../../core/language';
import { Badge, DatePipe, Empty, PageHeader, Time } from '../../kit';
import { DeviceContext } from './device-context';
import { StatusBadges } from './status-badges';

/**
 * DevicePage frames one device: H1 with status, liveness line, and the tab
 * outlet. Tabs live in the side menu; on narrow screens, where the menu is a
 * drawer, they repeat here as links.
 */
@Component({
  selector: 'gk-device',
  imports: [RouterOutlet, RouterLink, RouterLinkActive, TranslatePipe, PageHeader, StatusBadges, Time, Badge, Empty, MatTooltip, DatePipe],
  providers: [DeviceContext],
  changeDetection: ChangeDetectionStrategy.OnPush,
  templateUrl: './device.html',
  styleUrl: './device.css',
})
export class DevicePage {
  readonly agentId = input.required<string>();

  protected readonly ctx = inject(DeviceContext);
  private readonly language = inject(Language);

  protected readonly board = computed(() => {
    const a = this.ctx.agent();
    const temp = a?.board?.temp_c;
    if (!a || !this.ctx.online() || temp === undefined || !a.board) return null;
    const t = (k: string, p?: Record<string, unknown>) => this.language.t(k, p);
    return {
      text: fmtBoardTemp(temp),
      level: boardTempLevel(temp),
      title: boardTitle(a.board, t),
      past: pastConditions(a.board).map((k) => t(k)),
    };
  });

  protected readonly tabs = [
    { path: 'monitor', label: 'nav.monitor' },
    { path: 'config', label: 'nav.config' },
    { path: 'service', label: 'nav.service' },
  ];

  constructor() {
    effect(() => this.ctx.agentId.set(this.agentId()));
  }
}
