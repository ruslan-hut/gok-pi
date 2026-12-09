import { ChangeDetectionStrategy, Component, computed, inject, input, output, signal } from '@angular/core';
import { FormsModule } from '@angular/forms';
import { MatButtonModule } from '@angular/material/button';
import { MatCheckboxModule } from '@angular/material/checkbox';
import { MatFormFieldModule } from '@angular/material/form-field';
import { MatInputModule } from '@angular/material/input';
import { MatSlideToggleModule } from '@angular/material/slide-toggle';
import { MatTooltip } from '@angular/material/tooltip';
import { TranslatePipe } from '@ngx-translate/core';
import { Api } from '../../../core/api';
import { Language } from '../../../core/language';
import { Notify } from '../../../core/notify';
import { AgentConfig, EmailProviderStatus, EmailRecipient, EmailReportsConfig } from '../../../core/types';
import { Badge, Cell, Icon, Table, TableColumn } from '../../../kit';
import { DEFAULT_EMAIL, EMAIL_RE, num } from './config-model';

type Kind = 'daily' | 'weekly' | 'monthly' | 'alerts';
const KINDS: readonly Kind[] = ['daily', 'weekly', 'monthly', 'alerts'];

/**
 * EmailReports edits who gets which report. A subscription per address is the
 * whole answer to "does this person get it"; the agent switch only gates all.
 */
@Component({
  selector: 'gk-config-email',
  imports: [
    FormsModule,
    MatButtonModule,
    MatCheckboxModule,
    MatFormFieldModule,
    MatInputModule,
    MatSlideToggleModule,
    MatTooltip,
    TranslatePipe,
    Icon,
    Badge,
    Table,
    Cell,
  ],
  changeDetection: ChangeDetectionStrategy.OnPush,
  templateUrl: './email-reports.html',
  styleUrls: ['./sections.css', './email-reports.css'],
})
export class EmailReports {
  readonly config = input.required<AgentConfig>();
  readonly agentId = input('');
  readonly disabled = input(false);
  readonly readonly = input(false);
  readonly configChange = output<AgentConfig>();

  private readonly api = inject(Api);
  private readonly notify = inject(Notify);
  private readonly language = inject(Language);

  protected readonly kinds = KINDS;
  protected readonly status = signal<EmailProviderStatus | null>(null);
  protected readonly testBusy = signal(false);
  protected readonly testMessage = signal<string | null>(null);
  protected readonly testError = signal<string | null>(null);

  /**
   * Row ids that follow the rows through removals, so the DOM of a deleted row
   * is not reused for the one that moves into its place.
   */
  private rowIds: number[] = [];
  private nextRowId = 0;

  protected readonly cfg = computed<EmailReportsConfig>(() => this.config().email_reports ?? DEFAULT_EMAIL);
  protected readonly locked = computed(() => this.disabled() || this.readonly());

  protected readonly columns = computed<TableColumn[]>(() => {
    const t = (k: string) => this.language.t(k);
    return [
      { key: 'address', label: t('configure.email.address') },
      ...KINDS.map((k) => ({ key: k, label: t(`configure.email.kinds.${k}`) })),
      { key: 'remove', label: '', width: '48px', hideOnMobile: this.readonly() },
    ];
  });

  protected readonly checks = computed(() => {
    const addresses = this.cfg().recipients.map((r) => r.address.trim());
    const daily = this.cfg()
      .recipients.filter((r) => r.daily)
      .map((r) => r.address.trim())
      .filter((a) => a !== '' && EMAIL_RE.test(a));
    const invalid = addresses.filter((a) => a !== '' && !EMAIL_RE.test(a));
    const blank = addresses.filter((a) => a === '').length;
    const duplicate = addresses.filter(
      (a, i) => a !== '' && addresses.findIndex((o) => o.toLowerCase() === a.toLowerCase()) !== i,
    );
    return { daily, invalid, blank, duplicate, canTest: daily.length > 0 && invalid.length === 0 };
  });

  protected readonly trackRow = (_: EmailRecipient, i: number) => this.rowId(i);

  constructor() {
    this.api
      .fetchEmailStatus()
      .then((s) => this.status.set(s))
      .catch(() => this.status.set(null));
  }

  private rowId(i: number): number {
    const n = this.cfg().recipients.length;
    if (this.rowIds.length !== n) {
      this.rowIds = Array.from({ length: n }, (_, k) => this.rowIds[k] ?? this.nextRowId++);
    }
    return this.rowIds[i];
  }

  protected invalid(r: EmailRecipient): boolean {
    const a = r.address.trim();
    return a !== '' && !EMAIL_RE.test(a);
  }

  private emit(patch: Partial<EmailReportsConfig>): void {
    this.configChange.emit({ ...this.config(), email_reports: { ...this.cfg(), ...patch } });
  }

  protected setEnabled(enabled: boolean): void {
    this.emit({ enabled });
  }

  /** The hour as typed; committed on blur so clearing the field to retype does not store 0. */
  protected readonly hourText = signal<string | null>(null);

  protected commitHour(): void {
    const text = this.hourText();
    this.hourText.set(null);
    if (text === null || text.trim() === '') return;
    const n = Number(text);
    if (!Number.isFinite(n)) return;
    const hour = Math.max(0, Math.min(23, Math.round(n)));
    if (hour !== this.cfg().send_hour) this.emit({ send_hour: hour });
  }

  protected patchRecipient(index: number, patch: Partial<EmailRecipient>): void {
    this.emit({ recipients: this.cfg().recipients.map((r, i) => (i === index ? { ...r, ...patch } : r)) });
  }

  protected setKind(index: number, kind: Kind, value: boolean): void {
    this.patchRecipient(index, { [kind]: value } as Partial<EmailRecipient>);
  }

  protected add(): void {
    this.emit({
      recipients: [
        ...this.cfg().recipients,
        { address: '', daily: false, weekly: false, monthly: false, alerts: false },
      ],
    });
  }

  protected remove(index: number): void {
    this.rowId(0);
    this.rowIds.splice(index, 1);
    this.emit({ recipients: this.cfg().recipients.filter((_, i) => i !== index) });
  }

  protected indexOf(r: EmailRecipient): number {
    return this.cfg().recipients.indexOf(r);
  }

  protected async sendTest(): Promise<void> {
    const id = this.agentId();
    if (!id) return;
    this.testBusy.set(true);
    this.testMessage.set(null);
    this.testError.set(null);
    try {
      const res = await this.api.sendEmailTest(id, this.checks().daily);
      this.testMessage.set(this.language.t('configure.email.testSent', { list: res.recipients.join(', ') }));
    } catch (err) {
      this.testError.set(this.notify.errorText(err));
    } finally {
      this.testBusy.set(false);
    }
  }
}
