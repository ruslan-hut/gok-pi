import {
  ChangeDetectionStrategy,
  Component,
  ElementRef,
  afterRenderEffect,
  computed,
  effect,
  inject,
  signal,
  untracked,
  viewChild,
} from '@angular/core';
import { MatButtonModule } from '@angular/material/button';
import { MatFormFieldModule } from '@angular/material/form-field';
import { MatSelectModule } from '@angular/material/select';
import { MatTooltip } from '@angular/material/tooltip';
import { TranslatePipe } from '@ngx-translate/core';
import { Api } from '../../../core/api';
import { Notify } from '../../../core/notify';
import { Icon } from '../../../kit';
import { DeviceContext } from '../device-context';
import { CopyButton } from './copy-button';

type LogStream = 'agent' | 'updater';

/**
 * LogViewer tails the agent's or the updater's journal through the control
 * server. It fetches on open and whenever the stream or line count changes.
 */
@Component({
  selector: 'gk-log-viewer',
  imports: [MatButtonModule, MatFormFieldModule, MatSelectModule, MatTooltip, Icon, TranslatePipe, CopyButton],
  changeDetection: ChangeDetectionStrategy.OnPush,
  templateUrl: './log-viewer.html',
  styleUrl: './log-viewer.css',
})
export class LogViewer {
  protected readonly ctx = inject(DeviceContext);
  private readonly api = inject(Api);
  private readonly notify = inject(Notify);

  protected readonly stream = signal<LogStream>('agent');
  protected readonly lines = signal(500);
  protected readonly logs = signal('');
  protected readonly loading = signal(false);
  protected readonly error = signal<string | null>(null);
  protected readonly disabled = computed(() => !this.ctx.online());

  protected readonly streams: readonly LogStream[] = ['agent', 'updater'];
  protected readonly lineOptions = [200, 500, 1000];

  private readonly box = viewChild<ElementRef<HTMLElement>>('box');
  private request = 0;

  constructor() {
    effect(() => {
      const id = this.ctx.agentId();
      const stream = this.stream();
      const lines = this.lines();
      const online = this.ctx.online();
      if (id && online) untracked(() => this.fetch(id, stream, lines));
    });
    afterRenderEffect(() => {
      this.logs();
      const el = this.box()?.nativeElement;
      if (el) el.scrollTop = el.scrollHeight;
    });
  }

  protected refresh(): void {
    const id = this.ctx.agentId();
    if (id) this.fetch(id, this.stream(), this.lines());
  }

  private async fetch(id: string, stream: LogStream, lines: number): Promise<void> {
    const req = ++this.request;
    this.loading.set(true);
    this.error.set(null);
    try {
      const text = await this.api.fetchAgentLogs(id, { stream, lines });
      if (req === this.request) this.logs.set(text);
    } catch (err) {
      if (req === this.request) this.error.set(this.notify.errorText(err));
    } finally {
      if (req === this.request) this.loading.set(false);
    }
  }
}
