import { ChangeDetectionStrategy, Component, computed, inject, input, linkedSignal } from '@angular/core';
import { MatButtonModule } from '@angular/material/button';
import { MatTooltip } from '@angular/material/tooltip';
import { RouterLink } from '@angular/router';
import { TranslatePipe } from '@ngx-translate/core';
import { Language } from '../../../core/language';
import { AgentConfig } from '../../../core/types';
import { Icon, Time } from '../../../kit';
import { DeviceContext, formatConfigDraft } from '../device-context';
import { HasUnsavedChanges } from '../unsaved-guard';
import { Advanced } from './advanced';
import { Batteries } from './batteries';
import { ChargerLinksStore } from './charger-links-store';
import { Chargers } from './chargers';
import { ConfigSection, SECTIONS, parseDraft } from './config-model';
import { DeviceSettings } from './device-settings';
import { EmailReports } from './email-reports';
import { Schedules } from './schedules';

interface SectionItem {
  id: ConfigSection;
  icon: string;
  label: string;
  meta: string | null;
  dirty: boolean;
}

/**
 * ConfigurePage edits one agent's configuration. Every section but EV chargers
 * edits the shared JSON draft in DeviceContext, so one Save sends them all;
 * charger links are server-global and save through their own endpoint.
 */
@Component({
  selector: 'gk-configure',
  imports: [
    RouterLink,
    TranslatePipe,
    MatButtonModule,
    MatTooltip,
    Icon,
    Time,
    Batteries,
    Schedules,
    Chargers,
    EmailReports,
    DeviceSettings,
    Advanced,
  ],
  providers: [ChargerLinksStore],
  changeDetection: ChangeDetectionStrategy.OnPush,
  templateUrl: './configure.html',
  styleUrl: './configure.css',
})
export class ConfigurePage implements HasUnsavedChanges {
  readonly section = input<string>('batteries');

  protected readonly ctx = inject(DeviceContext);
  protected readonly chargers = inject(ChargerLinksStore);
  private readonly language = inject(Language);

  protected readonly active = computed<ConfigSection>(() => {
    const s = this.section() as ConfigSection;
    const known = SECTIONS.some((x) => x.id === s);
    if (!known || (s === 'advanced' && this.ctx.readonly())) return 'batteries';
    return s;
  });

  /** The draft as a config; an unparseable draft keeps the last valid one. */
  protected readonly local = linkedSignal<
    { draft: string; config: AgentConfig | null; env: string | undefined },
    AgentConfig | null
  >({
    source: () => ({
      draft: this.ctx.draft(),
      config: this.ctx.config(),
      env: this.ctx.agent()?.agent.env,
    }),
    computation: (s, prev) => {
      const parsed = parseDraft(s.draft, s.config, s.env);
      return parsed || !s.draft ? parsed : (prev?.value ?? null);
    },
  });

  /** Which sections differ from what is stored, compared key by key. */
  protected readonly dirtyBy = computed(() => {
    const clean = { device: false, batteries: false, schedules: false, email: false };
    if (!this.ctx.dirty()) return clean;
    let current: Partial<AgentConfig>;
    let saved: Partial<AgentConfig>;
    try {
      current = JSON.parse(this.ctx.draft() || '{}');
      saved = JSON.parse(formatConfigDraft(this.ctx.config()));
    } catch {
      return { device: true, batteries: true, schedules: true, email: true };
    }
    const differs = (k: keyof AgentConfig) =>
      JSON.stringify(current[k] ?? null) !== JSON.stringify(saved[k] ?? null);
    return {
      device: differs('device_name') || differs('env') || differs('timezone'),
      batteries: differs('batteries'),
      schedules: differs('schedules'),
      email: differs('email_reports'),
    };
  });

  protected readonly items = computed<SectionItem[]>(() => {
    const t = (k: string, p?: Record<string, unknown>) => this.language.t(k, p);
    const cfg = this.local();
    const d = this.dirtyBy();
    const batteries = cfg?.batteries.length ?? 0;
    const schedules = cfg?.schedules.length ?? 0;
    const enabled = cfg?.schedules.filter((s) => s.enabled).length ?? 0;
    const email = cfg?.email_reports;
    const ch = this.chargers.summary();
    const meta: Record<ConfigSection, string | null> = {
      batteries: batteries ? t('configure.meta.configured', { count: batteries }) : t('configure.meta.none'),
      schedules: schedules
        ? t('configure.meta.enabledOf', { enabled, total: schedules })
        : t('configure.meta.none'),
      chargers: !ch
        ? null
        : ch.active > 0
          ? t('configure.meta.linkedActive', { links: ch.links, active: ch.active })
          : ch.links
            ? t('configure.meta.linked', { links: ch.links })
            : t('configure.meta.none'),
      email: email?.enabled
        ? t('configure.meta.emailOn', { count: email.recipients.length })
        : t('configure.meta.off'),
      device: cfg?.timezone || t('configure.meta.noTimezone'),
      advanced: t('configure.meta.rawJson'),
    };
    const dirty: Record<ConfigSection, boolean> = {
      batteries: d.batteries,
      schedules: d.schedules,
      chargers: this.chargers.dirty(),
      email: d.email,
      device: d.device,
      advanced: this.ctx.dirty(),
    };
    return SECTIONS.filter((s) => s.id !== 'advanced' || !this.ctx.readonly()).map((s) => ({
      id: s.id,
      icon: s.icon,
      label: t(`configure.sections.${s.id}`),
      meta: meta[s.id],
      dirty: dirty[s.id],
    }));
  });

  protected readonly dirtyLabels = computed(() =>
    this.items()
      .filter((i) => i.dirty && i.id !== 'advanced' && i.id !== 'chargers')
      .map((i) => i.label)
      .join(', '),
  );

  protected readonly busy = computed(() => this.ctx.saving() || this.ctx.readonly());

  hasUnsavedChanges(): boolean {
    return this.ctx.dirty() || this.chargers.dirty();
  }

  discardChanges(): void {
    this.ctx.reset();
  }

  protected change(cfg: AgentConfig): void {
    this.ctx.setDraft(formatConfigDraft(cfg));
  }
}
