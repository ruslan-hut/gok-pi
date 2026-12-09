import { ChangeDetectionStrategy, Component, inject, signal } from '@angular/core';
import { MatButtonModule } from '@angular/material/button';
import { TranslatePipe, TranslateService } from '@ngx-translate/core';
import { Api } from '../../../core/api';
import { Confirm } from '../../../core/confirm';
import { Notify } from '../../../core/notify';
import { Icon, NumPipe, Time } from '../../../kit';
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

  protected readonly restarting = signal(false);
  protected readonly restartMessage = signal<string | null>(null);
  protected readonly restartError = signal<string | null>(null);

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
