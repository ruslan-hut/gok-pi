import { ChangeDetectionStrategy, Component, inject, signal } from '@angular/core';
import { MatButtonModule } from '@angular/material/button';
import { TranslatePipe, TranslateService } from '@ngx-translate/core';
import { Router } from '@angular/router';
import { Agents } from '../../../core/agents';
import { Api } from '../../../core/api';
import { Language } from '../../../core/language';
import { Confirm } from '../../../core/confirm';
import { Notify } from '../../../core/notify';
import { Icon, NumPipe, Time, fmtDate } from '../../../kit';
import { DeviceContext } from '../device-context';
import { AlarmHistory } from './alarm-history';
import { BatteryScan } from './battery-scan';
import { LogViewer } from './log-viewer';
import { StatusMessage } from './status-message';

/**
 * ServicePage holds the maintenance tools: the agent process (facts and
 * restart), the battery scan, the alarm history, logs and the raw status frame. Everything is
 * open; actions that change the device need a session and an online agent.
 */
@Component({
  selector: 'gk-service',
  imports: [MatButtonModule, TranslatePipe, Icon, NumPipe, Time, AlarmHistory, BatteryScan, LogViewer, StatusMessage],
  changeDetection: ChangeDetectionStrategy.OnPush,
  templateUrl: './service.html',
  styleUrl: './service.css',
})
export class ServicePage {
  protected readonly ctx = inject(DeviceContext);
  private readonly api = inject(Api);
  private readonly confirm = inject(Confirm);
  private readonly notify = inject(Notify);
  private readonly translate = inject(TranslateService);
  private readonly agents = inject(Agents);
  private readonly language = inject(Language);
  private readonly router = inject(Router);

  protected readonly restarting = signal(false);
  protected readonly restartMessage = signal<string | null>(null);
  protected readonly restartError = signal<string | null>(null);

  protected readonly deleting = signal(false);
  protected readonly deleteError = signal<string | null>(null);

  /** deleteAgent removes this offline agent after a confirmation that lists what goes. */
  protected async deleteAgent(): Promise<void> {
    const id = this.ctx.agentId();
    const agent = this.ctx.agent();
    if (!id || !agent || this.ctx.online()) return;
    const t = (k: string, p?: Record<string, unknown>) => this.translate.instant(k, p) as string;
    const lastSeen = agent.last_seen ? fmtDate(this.language.locale(), agent.last_seen) : t('service.agent.never');
    const ok = await this.confirm.ask({
      title: t('service.agent.deleteTitle'),
      message: t('service.agent.deleteConfirm'),
      details: [
        t('service.agent.deleteId', { id }),
        t('service.agent.deleteName', { name: this.ctx.name() }),
        t('service.agent.deleteLastSeen', { at: lastSeen }),
        t('service.agent.deleteWhat'),
        t('service.agent.deleteKept'),
      ],
      confirm: t('service.agent.delete'),
      cancel: t('common.cancel'),
      danger: true,
    });
    if (!ok) return;
    this.deleting.set(true);
    this.deleteError.set(null);
    try {
      await this.api.deleteAgent(id);
      this.agents.forget(id);
      this.notify.info('service.agent.deleted', { name: this.ctx.name() });
      await this.router.navigateByUrl('/overview');
    } catch (err) {
      this.deleteError.set(this.notify.errorText(err));
    } finally {
      this.deleting.set(false);
    }
  }

  protected async restart(): Promise<void> {
    const id = this.ctx.agentId();
    if (!id) return;
    const t = (k: string) => this.translate.instant(k) as string;
    const ok = await this.confirm.ask({
      title: t('service.agent.restartTitle'),
      message: t('service.agent.restartConfirm'),
      confirm: t('service.agent.restart'),
      cancel: t('common.cancel'),
      danger: true,
    });
    if (!ok) return;
    this.restarting.set(true);
    this.restartMessage.set(null);
    this.restartError.set(null);
    try {
      await this.api.restartAgent(id);
      this.restartMessage.set('service.agent.restartRequested');
    } catch (err) {
      this.restartError.set(this.notify.errorText(err));
    } finally {
      this.restarting.set(false);
    }
  }
}
