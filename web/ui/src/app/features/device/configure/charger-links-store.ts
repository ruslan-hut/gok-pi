import { Injectable, computed, effect, inject, signal, untracked } from '@angular/core';
import { Api, ApiError } from '../../../core/api';
import { Auth } from '../../../core/auth';
import { Notify } from '../../../core/notify';
import { RowKeys } from './config-model';
import { ChargerLink, ChargerSession } from '../../../core/types';
import { DeviceContext } from '../device-context';

/** matchesLink reports whether an active session belongs to this link. */
export function matchesLink(session: ChargerSession, link: ChargerLink): boolean {
  if (link.location_id && session.location_id === link.location_id) return true;
  return link.charge_point_ids.includes(session.charge_point_id);
}

export function newLink(agentId: string, batteryName: string): ChargerLink {
  return {
    name: '',
    enabled: true,
    location_id: '',
    charge_point_ids: [],
    agent_id: agentId,
    battery_name: batteryName,
    power_limit: 3000,
    soc_limit: 20,
    max_duration_min: 240,
  };
}

/**
 * ChargerLinksStore edits the links between evsys charging locations and this
 * agent's batteries. Links are server-global, not part of the agent config, so
 * they have their own load/save cycle: only this agent's links are shown and
 * the others are carried through untouched, since the endpoint replaces the set.
 * Provided by ConfigurePage so edits survive switching sections.
 */
@Injectable()
export class ChargerLinksStore {
  private readonly api = inject(Api);
  private readonly notify = inject(Notify);

  private readonly agentId = inject(DeviceContext).agentId;
  private readonly all = signal<ChargerLink[]>([]);

  private readonly auth = inject(Auth);
  /** Nothing to load without a session (signing out mid-page). */
  readonly locked = computed(() => !this.auth.loggedIn());

  readonly links = signal<ChargerLink[]>([]);
  readonly sessions = signal<ChargerSession[]>([]);
  readonly loaded = signal(false);
  readonly loading = signal(false);
  readonly saving = signal(false);
  readonly dirty = signal(false);
  readonly error = signal<string | null>(null);

  /** Null until loaded: the section list must not claim "none" for unseen data. */
  readonly summary = computed(() =>
    this.loaded() ? { links: this.links().length, active: this.sessions().length } : null,
  );

  constructor() {
    effect(() => {
      const id = this.agentId();
      const locked = this.locked();
      untracked(() => {
        if (locked) this.clear();
        else if (id) this.load();
      });
    });
  }

  /** Bumped by every load and save, so a late load cannot overwrite a newer result. */
  private seq = 0;
  private readonly keys = new RowKeys();

  /** rowKey is a stable track key for the link at index, not stored in the link. */
  rowKey(index: number): number {
    return this.keys.at(index, this.links().length);
  }

  /** clear drops what a signed-out visitor must not see. */
  private clear(): void {
    ++this.seq;
    this.all.set([]);
    this.links.set([]);
    this.sessions.set([]);
    this.keys.reset();
    this.dirty.set(false);
    this.error.set(null);
    this.loaded.set(false);
    this.loading.set(false);
  }

  async load(): Promise<void> {
    const id = this.agentId();
    if (!id || this.locked()) return;
    const req = ++this.seq;
    this.loading.set(true);
    try {
      const [fetched, active] = await Promise.all([
        this.api.fetchChargerLinks(),
        this.api.fetchChargerSessions().catch(() => [] as ChargerSession[]),
      ]);
      if (req !== this.seq || id !== this.agentId()) return;
      this.all.set(fetched ?? []);
      this.keys.reset();
      this.links.set((fetched ?? []).filter((l) => l.agent_id === id));
      this.sessions.set((active ?? []).filter((s) => s.agent_id === id));
      this.dirty.set(false);
      this.error.set(null);
      this.loaded.set(true);
    } catch (err) {
      if (req !== this.seq) return;
      // A 401 here is an expired session: the auth layer signs out and the effect clears.
      this.error.set(err instanceof ApiError && err.status === 401 ? null : this.notify.errorText(err));
    } finally {
      if (req === this.seq) this.loading.set(false);
    }
  }

  update(index: number, patch: Partial<ChargerLink>): void {
    this.links.update((cur) => cur.map((l, i) => (i === index ? { ...l, ...patch } : l)));
    this.dirty.set(true);
  }

  add(batteryName: string): void {
    const id = this.agentId();
    if (!id) return;
    this.links.update((cur) => [...cur, newLink(id, batteryName)]);
    this.dirty.set(true);
  }

  remove(index: number): void {
    this.keys.remove(index);
    this.links.update((cur) => cur.filter((_, i) => i !== index));
    this.dirty.set(true);
  }

  async save(): Promise<void> {
    const id = this.agentId();
    if (!id) return;
    const req = ++this.seq;
    this.loading.set(false);
    this.saving.set(true);
    this.error.set(null);
    try {
      const others = this.all().filter((l) => l.agent_id !== id);
      const stored = await this.api.saveChargerLinks([...others, ...this.links()]);
      if (req !== this.seq) return;
      this.all.set(stored ?? []);
      this.keys.reset();
      this.links.set((stored ?? []).filter((l) => l.agent_id === id));
      this.dirty.set(false);
      this.notify.info('configure.chargers.saved');
    } catch (err) {
      this.error.set(this.notify.errorText(err));
    } finally {
      this.saving.set(false);
    }
  }
}
