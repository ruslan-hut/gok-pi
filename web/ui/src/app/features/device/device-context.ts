import { DestroyRef, Injectable, computed, effect, inject, signal, untracked } from '@angular/core';
import { Agents, deviceLabel } from '../../core/agents';
import { Api } from '../../core/api';
import { Auth } from '../../core/auth';
import { Notify } from '../../core/notify';
import { AgentConfig } from '../../core/types';

/** formatConfigDraft renders the editable part of a config as the JSON draft. */
export function formatConfigDraft(config: AgentConfig | null): string {
  return JSON.stringify(
    {
      device_name: config?.device_name ?? '',
      env: config?.env ?? '',
      timezone: config?.timezone ?? '',
      revision: config?.revision ?? 0,
      batteries: config?.batteries ?? [],
      schedules: config?.schedules ?? [],
      email_reports: config?.email_reports ?? null,
    },
    null,
    2,
  );
}

/**
 * DeviceContext is the state of one device page, shared by its tabs: the agent,
 * its stored config with the editable JSON draft (optimistic locking by
 * revision), and commands. Provided by DevicePage, so it lives as long as the
 * device is open and switching tabs keeps an unsaved draft.
 */
@Injectable()
export class DeviceContext {
  private readonly agents = inject(Agents);
  private readonly api = inject(Api);
  private readonly auth = inject(Auth);
  private readonly notify = inject(Notify);

  readonly agentId = signal<string>('');
  readonly agent = computed(() => this.agents.agents()[this.agentId()]);
  readonly online = computed(() => {
    const a = this.agent();
    return a ? a.connected !== false : false;
  });
  /** readonly: nothing can be changed, for the role or because the agent is offline. */
  readonly readonly = computed(() => this.auth.readonly() || !this.online());
  readonly isAdmin = this.auth.isAdmin;
  readonly agentsLoaded = this.agents.loaded;

  readonly config = signal<AgentConfig | null>(null);
  readonly draft = signal('');
  readonly dirty = signal(false);
  readonly loading = signal(false);
  readonly saving = signal(false);
  readonly error = signal<string | null>(null);

  readonly name = computed(
    () => this.config()?.device_name || deviceLabel(this.agent(), this.agentId()),
  );
  readonly batteryNames = computed(() => this.config()?.batteries?.map((b) => b.name) ?? []);

  constructor() {
    effect(() => {
      const id = this.agentId();
      untracked(() => this.load(id));
    });
    const off = this.agents.onConfigUpdate((id, cfg) => this.remoteUpdate(id, cfg));
    inject(DestroyRef).onDestroy(off);
  }

  private async load(id: string): Promise<void> {
    this.config.set(null);
    this.draft.set('');
    this.dirty.set(false);
    this.error.set(null);
    if (!id) return;
    this.loading.set(true);
    try {
      const cfg = await this.api.fetchAgentConfig(id);
      if (id !== this.agentId()) return;
      this.config.set(cfg);
      this.draft.set(formatConfigDraft(cfg));
      if (cfg) this.agents.setDeviceName(id, cfg.device_name ?? '');
    } catch (err) {
      if (id !== this.agentId()) return;
      this.draft.set(formatConfigDraft(null));
      this.error.set(this.notify.errorText(err));
    } finally {
      if (id === this.agentId()) this.loading.set(false);
    }
  }

  private remoteUpdate(id: string, cfg: AgentConfig): void {
    if (id !== this.agentId()) return;
    this.config.set(cfg);
    this.error.set(null);
    if (this.dirty()) {
      this.notify.info('device.remoteChanged');
    } else {
      this.draft.set(formatConfigDraft(cfg));
    }
  }

  setDraft(value: string): void {
    this.draft.set(value);
    this.dirty.set(true);
  }

  reset(): void {
    this.draft.set(formatConfigDraft(this.config()));
    this.dirty.set(false);
    this.error.set(null);
  }

  async save(): Promise<void> {
    const id = this.agentId();
    if (!id) return;
    const current = this.config();
    this.saving.set(true);
    this.error.set(null);
    try {
      let parsed: Partial<AgentConfig>;
      try {
        parsed = JSON.parse(this.draft()) as Partial<AgentConfig>;
      } catch {
        this.error.set(this.notify.errorText(new Error('device.invalidJson')));
        return;
      }
      const updated = await this.api.updateAgentConfig(id, {
        device_name:
          typeof parsed.device_name === 'string' ? parsed.device_name : (current?.device_name ?? ''),
        env: typeof parsed.env === 'string' ? parsed.env : (current?.env ?? ''),
        timezone: typeof parsed.timezone === 'string' ? parsed.timezone : (current?.timezone ?? ''),
        revision: typeof parsed.revision === 'number' ? parsed.revision : (current?.revision ?? 0),
        batteries: Array.isArray(parsed.batteries) ? parsed.batteries : [],
        schedules: Array.isArray(parsed.schedules) ? parsed.schedules : [],
        email_reports:
          parsed.email_reports !== undefined ? parsed.email_reports : (current?.email_reports ?? null),
      });
      this.config.set(updated);
      this.draft.set(formatConfigDraft(updated));
      this.dirty.set(false);
      this.agents.setDeviceName(id, updated.device_name ?? '');
      this.notify.info('device.saved');
    } catch (err) {
      this.error.set(this.notify.errorText(err));
    } finally {
      this.saving.set(false);
    }
  }

  /** command sends an agent command; read-only sessions get a login hint instead. */
  async command(command: string, target: string, payload?: unknown): Promise<boolean> {
    if (!this.online()) {
      this.notify.info('monitor.offline');
      return false;
    }
    if (this.readonly()) {
      this.notify.info('device.loginToCommand');
      return false;
    }
    const id = this.agentId();
    if (!id || !this.agent()) return false;
    try {
      await this.api.sendCommand(id, command, target, payload);
      this.notify.info('device.commandSent', { command, target });
      return true;
    } catch (err) {
      this.notify.error(err);
      return false;
    }
  }

  /** resetGoal clears a run-once schedule's reached goal on its battery. */
  resetGoal(scheduleName: string): Promise<boolean> {
    const schedule = this.config()?.schedules.find((s) => s.name === scheduleName);
    const telemetry = this.agent()?.telemetry;
    const battery = schedule?.battery_name || (telemetry ? (Object.keys(telemetry)[0] ?? '') : '');
    return this.command('reset_goal', battery, { schedule_name: scheduleName });
  }
}
