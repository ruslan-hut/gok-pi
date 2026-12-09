import { Injectable, computed, effect, inject, signal, untracked } from '@angular/core';
import { Api } from './api';
import { Auth } from './auth';
import { Notify } from './notify';
import {
  AgentConfig,
  AgentSummary,
  AgentSummaryWithDeviceName,
  AgentsMap,
  DashboardMessage,
  TelemetrySnapshot,
} from './types';

const OFFLINE_GRACE_MS = 2 * 60 * 1000;

function isConnected(agent: AgentSummary): boolean {
  if (agent.connected === false) return false;
  const lastSeen = new Date(agent.last_seen).getTime();
  if (Number.isNaN(lastSeen)) return false;
  return Date.now() - lastSeen <= OFFLINE_GRACE_MS;
}

/** deviceLabel is the name shown for an agent everywhere. */
export function deviceLabel(a: AgentSummaryWithDeviceName | undefined, fallback = ''): string {
  return a?.device_name || a?.agent.hostname || a?.agent.id || fallback;
}

/**
 * Agents is the live agent list: REST snapshot on start, then the /api/ui
 * WebSocket (snapshot, summary, telemetry, removal and config updates), with
 * reconnect backoff. Reconnects when the session changes so the socket carries
 * the current token.
 */
@Injectable({ providedIn: 'root' })
export class Agents {
  private readonly api = inject(Api);
  private readonly auth = inject(Auth);
  private readonly notify = inject(Notify);

  private readonly map = signal<AgentsMap>({});
  readonly agents = this.map.asReadonly();
  readonly list = computed(() =>
    Object.values(this.map()).sort(
      (a, b) =>
        Number(b.connected !== false) - Number(a.connected !== false) ||
        deviceLabel(a).localeCompare(deviceLabel(b)),
    ),
  );
  readonly connectionActive = signal(false);
  /** loaded turns true after the first agent list arrived (or failed). */
  readonly loaded = signal(false);

  /** The agent whose raw WebSocket frames the service page previews. */
  readonly watchedAgentId = signal<string | undefined>(undefined);
  readonly lastStatusMessage = signal('');
  readonly statusMessageFrozen = signal(false);

  private readonly configListeners = new Set<(agentId: string, cfg: AgentConfig) => void>();
  private readonly prefetched = new Set<string>();
  /** generation changes on every start/stop, so a response from a previous session is dropped. */
  private generation = 0;
  /** failedOpens counts sockets that closed without opening; a rejected token looks like that. */
  private failedOpens = 0;
  private socket: WebSocket | null = null;
  private retryMs = 1000;
  private retryTimer: ReturnType<typeof setTimeout> | undefined;

  constructor() {
    // The list and the socket follow the session: loaded and connected once
    // signed in, dropped on sign-out, reconnected when the token changes.
    effect(() => {
      const active = this.auth.loggedIn();
      this.auth.token();
      untracked(() => (active ? this.start() : this.stop(true)));
    });
    setInterval(() => this.refreshConnected(), 30_000);
    effect(() => {
      this.watchedAgentId();
      untracked(() => {
        this.statusMessageFrozen.set(false);
        this.lastStatusMessage.set('');
      });
    });
  }

  private start(): void {
    this.stop(false);
    this.load();
    this.connect();
  }

  private stop(forget: boolean): void {
    this.generation++;
    this.failedOpens = 0;
    clearTimeout(this.retryTimer);
    const old = this.socket;
    this.socket = null;
    old?.close();
    this.retryMs = 1000;
    this.connectionActive.set(false);
    if (forget) {
      this.map.set({});
      this.loaded.set(false);
      this.prefetched.clear();
    }
  }

  get(agentId: string): AgentSummaryWithDeviceName | undefined {
    return this.map()[agentId];
  }

  /** onConfigUpdate subscribes to config.updated frames; returns an unsubscribe. */
  onConfigUpdate(fn: (agentId: string, cfg: AgentConfig) => void): () => void {
    this.configListeners.add(fn);
    return () => this.configListeners.delete(fn);
  }

  setDeviceName(agentId: string, name: string): void {
    this.map.update((prev) => {
      const a = prev[agentId];
      return a ? { ...prev, [agentId]: { ...a, device_name: name } } : prev;
    });
  }

  /** forget drops a deleted agent from the list. */
  forget(agentId: string): void {
    this.prefetched.delete(agentId);
    this.map.update((prev) => {
      if (!(agentId in prev)) return prev;
      const next = { ...prev };
      delete next[agentId];
      return next;
    });
  }

  private async load(): Promise<void> {
    const gen = this.generation;
    try {
      const list = await this.api.fetchAgents();
      if (gen !== this.generation) return;
      this.map.update((prev) => {
        const next = { ...prev };
        for (const agent of list) {
          next[agent.agent.id] = {
            ...(prev[agent.agent.id] ?? agent),
            ...agent,
            connected: isConnected(agent),
            device_name: prev[agent.agent.id]?.device_name,
          };
        }
        return next;
      });
      for (const agent of list) this.prefetchConfig(agent.agent.id);
    } catch (err) {
      if (gen === this.generation) this.notify.error(err);
    } finally {
      if (gen === this.generation) this.loaded.set(true);
    }
  }

  private prefetchConfig(agentId: string): void {
    if (this.prefetched.has(agentId)) return;
    this.prefetched.add(agentId);
    const gen = this.generation;
    this.api
      .fetchAgentConfig(agentId)
      .then((cfg) => {
        if (cfg && gen === this.generation) this.setDeviceName(agentId, cfg.device_name ?? '');
      })
      .catch(() => {
        if (gen === this.generation) this.prefetched.delete(agentId);
      });
  }

  private wsUrl(): string {
    const protocol = location.protocol === 'https:' ? 'wss' : 'ws';
    const token = this.auth.currentToken();
    const q = token ? `?token=${encodeURIComponent(token)}` : '';
    return `${protocol}://${location.host}/api/ui${q}`;
  }

  private connect(): void {
    const socket = new WebSocket(this.wsUrl());
    this.socket = socket;
    let opened = false;
    socket.onopen = () => {
      opened = true;
      this.failedOpens = 0;
      this.connectionActive.set(true);
      this.retryMs = 1000;
    };
    socket.onmessage = (event) => {
      let msg: DashboardMessage;
      try {
        msg = JSON.parse(event.data) as DashboardMessage;
      } catch {
        return;
      }
      this.capture(msg, event.data as string);
      this.handle(msg);
    };
    socket.onclose = () => {
      if (this.socket !== socket) return;
      this.connectionActive.set(false);
      // The server refuses a dead session before the upgrade, which the
      // browser reports only as a close: ask whether the session still holds.
      if (!opened && ++this.failedOpens % 3 === 0) void this.auth.init();
      this.retryTimer = setTimeout(() => {
        this.retryMs = Math.min(this.retryMs * 2, 8000);
        this.connect();
      }, this.retryMs);
    };
    socket.onerror = () => {
      if (this.socket === socket) this.connectionActive.set(false);
    };
  }

  private capture(msg: DashboardMessage, raw: string): void {
    const watched = this.watchedAgentId();
    if (!watched || this.statusMessageFrozen()) return;
    let id: string | undefined;
    switch (msg.type) {
      case 'agent.telemetry':
      case 'agent.removed':
      case 'config.updated':
        id = msg.agent_id;
        break;
      case 'agent.summary':
        id = msg.agent.agent.id;
        break;
    }
    if (id === watched) this.lastStatusMessage.set(raw);
  }

  private handle(msg: DashboardMessage): void {
    switch (msg.type) {
      case 'agents.snapshot':
        this.loaded.set(true);
        this.map.update((prev) => {
          const next: AgentsMap = { ...prev };
          const seen = new Set<string>();
          for (const agent of msg.agents) {
            seen.add(agent.agent.id);
            const existing = prev[agent.agent.id];
            next[agent.agent.id] = {
              ...(existing ?? agent),
              ...agent,
              connected: isConnected(agent),
              device_name: existing?.device_name,
            };
          }
          for (const id of Object.keys(next)) {
            if (!seen.has(id)) next[id] = { ...next[id], connected: false };
          }
          return next;
        });
        msg.agents.forEach((a) => this.prefetchConfig(a.agent.id));
        break;
      case 'agent.summary': {
        const agent = msg.agent;
        const before = this.map()[agent.agent.id];
        if (before && before.connected !== false && agent.connected === false) {
          this.notify.info('agents.disconnected', { name: deviceLabel(before, agent.agent.id) });
        }
        this.map.update((prev) => ({
          ...prev,
          [agent.agent.id]: {
            ...agent,
            connected: isConnected(agent),
            device_name: prev[agent.agent.id]?.device_name,
          },
        }));
        this.prefetchConfig(agent.agent.id);
        break;
      }
      case 'agent.telemetry':
        this.updateTelemetry(msg.agent_id, msg.snapshot);
        break;
      case 'agent.removed':
        // Sent when an agent is deleted; a disconnect is an agent.summary with connected false.
        this.forget(msg.agent_id);
        break;
      case 'config.updated':
        this.setDeviceName(msg.agent_id, msg.config.device_name ?? '');
        this.configListeners.forEach((fn) => fn(msg.agent_id, msg.config));
        break;
    }
  }

  private updateTelemetry(agentId: string, snapshot: TelemetrySnapshot): void {
    this.map.update((prev) => {
      const current = prev[agentId];
      if (!current) return prev;
      return {
        ...prev,
        [agentId]: { ...current, telemetry: { ...current.telemetry, [snapshot.name]: snapshot } },
      };
    });
  }

  private refreshConnected(): void {
    this.map.update((prev) => {
      let changed = false;
      const next: AgentsMap = {};
      for (const [id, agent] of Object.entries(prev)) {
        const connected = agent.connected !== false && isConnected(agent);
        if (connected !== agent.connected) changed = true;
        next[id] = { ...agent, connected };
      }
      return changed ? next : prev;
    });
  }
}
