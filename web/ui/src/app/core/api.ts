import { HttpClient, HttpErrorResponse, HttpParams } from '@angular/common/http';
import { Injectable, inject } from '@angular/core';
import { Observable, firstValueFrom } from 'rxjs';
import {
  AgentConfig,
  AgentSummary,
  BatteryScanRequest,
  BatteryScanResult,
  ChargerLink,
  ChargerSession,
  DBRecordsQuery,
  DBRecordsResponse,
  DBStatsResponse,
  EmailProviderStatus,
  HistoryResponse,
  PriceLimits,
  PricesState,
  RecommendationResponse,
  RecommendationSite,
  SessionsResponse,
  SiteEvent,
  SiteEvaluationRecord,
  AgentDeleted,
} from './types';

/**
 * ApiError carries the HTTP status and the server's text. `key` is an i18n key
 * for what the UI explains itself (401, no connection) and for a failure the
 * server sent no text for; otherwise show `message`.
 */
export class ApiError extends Error {
  constructor(
    message: string,
    readonly status: number,
    readonly key?: string,
  ) {
    super(message);
  }
}

export interface AgentConfigPayload {
  device_name?: string;
  env?: string;
  timezone?: string;
  revision: number;
  batteries: AgentConfig['batteries'];
  schedules: AgentConfig['schedules'];
  email_reports?: AgentConfig['email_reports'];
}

export interface LogRequest {
  lines?: number;
  stream?: string;
}

export interface EmailTestResponse {
  sent: boolean;
  recipients: string[];
}

function params(obj: Record<string, string | number | undefined | null>): HttpParams {
  let p = new HttpParams();
  for (const [k, v] of Object.entries(obj)) {
    if (v !== undefined && v !== null && v !== '' && v !== 0) p = p.set(k, String(v));
  }
  return p;
}

function enc(id: string): string {
  return encodeURIComponent(id);
}

/** Api wraps every /api endpoint the dashboard uses; the API itself is unchanged. */
@Injectable({ providedIn: 'root' })
export class Api {
  private readonly http = inject(HttpClient);

  private async call<T>(obs: Observable<T>, fallbackKey: string): Promise<T> {
    try {
      return await firstValueFrom(obs);
    } catch (err) {
      throw toApiError(err, fallbackKey);
    }
  }

  fetchAgents(): Promise<AgentSummary[]> {
    return this.call(this.http.get<AgentSummary[]>('/api/agents'), 'errors.loadAgents');
  }

  sendCommand(agentId: string, command: string, target: string, payload?: unknown): Promise<void> {
    const body: Record<string, unknown> = { command, target };
    if (payload !== undefined) body['payload'] = payload;
    return this.call(
      this.http.post(`/api/agents/${enc(agentId)}`, body, { responseType: 'text' }),
      'errors.command',
    ).then(() => undefined);
  }

  async fetchAgentConfig(agentId: string): Promise<AgentConfig | null> {
    try {
      return await this.call(
        this.http.get<AgentConfig>(`/api/agents/${enc(agentId)}/config`),
        'errors.loadConfig',
      );
    } catch (err) {
      if (err instanceof ApiError && err.status === 404) return null;
      throw err;
    }
  }

  updateAgentConfig(agentId: string, payload: AgentConfigPayload): Promise<AgentConfig> {
    return this.call(
      this.http.put<AgentConfig>(`/api/agents/${enc(agentId)}/config`, payload),
      'errors.saveConfig',
    );
  }

  fetchAgentLogs(agentId: string, opts: LogRequest = {}): Promise<string> {
    return this.call(
      this.http.get(`/api/agents/${enc(agentId)}/logs`, {
        params: params({ lines: opts.lines, stream: opts.stream }),
        responseType: 'text',
      }),
      'errors.loadLogs',
    );
  }

  async fetchAgentEvents(agentId: string, from?: string, to?: string): Promise<SiteEvent[]> {
    const res = await this.call(
      this.http.get<{ events: SiteEvent[] }>(`/api/agents/${enc(agentId)}/events`, { params: params({ from, to }) }),
      'errors.loadEvents',
    );
    return res.events ?? [];
  }

  fetchPrices(): Promise<PricesState> {
    return this.call(this.http.get<PricesState>('/api/prices'), 'errors.loadPrices');
  }

  fetchPriceLimits(): Promise<PriceLimits> {
    return this.call(this.http.get<PriceLimits>('/api/price-limits'), 'errors.loadPriceLimits');
  }

  savePriceLimits(limits: PriceLimits): Promise<PriceLimits> {
    return this.call(
      this.http.put<PriceLimits>('/api/price-limits', limits),
      'errors.savePriceLimits',
    );
  }

  exportPricesURL(start: string, end: string): string {
    return `/api/prices/export?start=${enc(start)}&end=${enc(end)}`;
  }

  fetchSessions(
    opts: { agentId?: string; hours?: number; since?: string; until?: string } = {},
  ): Promise<SessionsResponse> {
    return this.call(
      this.http.get<SessionsResponse>('/api/sessions', {
        params: params({
          agent_id: opts.agentId,
          since: opts.since,
          until: opts.until,
          hours: opts.hours,
        }),
      }),
      'errors.loadSessions',
    );
  }

  fetchHistory(opts: {
    agentId?: string;
    battery?: string;
    hours?: number;
    since?: string;
    until?: string;
  }): Promise<HistoryResponse> {
    return this.call(
      this.http.get<HistoryResponse>('/api/history', {
        params: params({
          agent_id: opts.agentId,
          battery: opts.battery,
          since: opts.since,
          until: opts.until,
          hours: opts.hours,
        }),
      }),
      'errors.loadHistory',
    );
  }

  fetchEmailStatus(): Promise<EmailProviderStatus> {
    return this.call(
      this.http.get<EmailProviderStatus>('/api/email/status'),
      'errors.loadEmailStatus',
    );
  }

  sendEmailTest(agentId: string, recipients: string[]): Promise<EmailTestResponse> {
    return this.call(
      this.http.post<EmailTestResponse>(`/api/agents/${enc(agentId)}/email-test`, { recipients }),
      'errors.sendTestEmail',
    );
  }

  fetchChargerLinks(): Promise<ChargerLink[]> {
    return this.call(this.http.get<ChargerLink[]>('/api/charger-links'), 'errors.loadChargerLinks');
  }

  /**
   * saveChargerLinks replaces the whole link set. Callers editing one agent's
   * links must merge them back into the full list first: the server stores a
   * single global set.
   */
  saveChargerLinks(links: ChargerLink[]): Promise<ChargerLink[]> {
    return this.call(
      this.http.put<ChargerLink[]>('/api/charger-links', links),
      'errors.saveChargerLinks',
    );
  }

  fetchChargerSessions(): Promise<ChargerSession[]> {
    return this.call(
      this.http.get<ChargerSession[]>('/api/charger-sessions'),
      'errors.loadChargerSessions',
    );
  }

  fetchDBStats(period?: { from: string; to: string }): Promise<DBStatsResponse> {
    return this.call(
      this.http.get<DBStatsResponse>('/api/db-stats', {
        params: params({ from: period?.from, to: period?.to }),
      }),
      'errors.loadDbStats',
    );
  }

  fetchDBRecords(q: DBRecordsQuery): Promise<DBRecordsResponse> {
    return this.call(
      this.http.get<DBRecordsResponse>('/api/db/records', {
        params: params({
          agent_id: q.agent_id,
          type: q.type,
          date_from: q.date_from,
          date_to: q.date_to,
          status: q.status,
          limit: q.limit,
          offset: q.offset,
        }),
      }),
      'errors.loadRecords',
    );
  }

  /**
   * restartAgent asks the agent to exit and let systemd start it again. There
   * is no reply to wait for: a successful restart looks like the socket dropping.
   */
  /** deleteAgent removes an agent the server has no connection to; its history stays. */
  deleteAgent(agentId: string): Promise<AgentDeleted> {
    return this.call(this.http.delete<AgentDeleted>(`/api/agents/${enc(agentId)}`), 'errors.deleteAgent');
  }

  restartAgent(agentId: string): Promise<void> {
    return this.call(
      this.http.post(`/api/agents/${enc(agentId)}/restart`, null, { responseType: 'text' }),
      'errors.restart',
    ).then(() => undefined);
  }

  /**
   * scanForBattery asks the agent to sweep an address range for its battery.
   * Takes seconds; an unset range means the subnet the battery is configured on.
   */
  scanForBattery(agentId: string, request: BatteryScanRequest = {}): Promise<BatteryScanResult> {
    return this.call(
      this.http.post<BatteryScanResult>(`/api/agents/${enc(agentId)}/scan-battery`, request),
      'errors.scan',
    );
  }

  async fetchRecommendationSites(): Promise<RecommendationSite[]> {
    const res = await this.call(
      this.http.get<{ sites: RecommendationSite[] }>('/api/recommendation/sites'),
      'errors.loadRecSites',
    );
    return res.sites ?? [];
  }

  fetchRecommendation(agentId: string, battery: string, date?: string): Promise<RecommendationResponse> {
    return this.call(
      this.http.get<RecommendationResponse>('/api/recommendation', {
        params: params({ agent_id: agentId, battery, date }),
      }),
      'errors.loadRec',
    );
  }

  recomputeRecommendation(agentId: string, battery: string, date?: string): Promise<RecommendationResponse> {
    return this.call(
      this.http.post<RecommendationResponse>('/api/recommendation', null, {
        params: params({ agent_id: agentId, battery, date }),
      }),
      'errors.recompute',
    );
  }

  async fetchRecommendationEvaluations(agentId: string, battery: string): Promise<SiteEvaluationRecord[]> {
    const res = await this.call(
      this.http.get<{ evaluations: SiteEvaluationRecord[] }>('/api/recommendation/evaluations', {
        params: params({ agent_id: agentId, battery }),
      }),
      'errors.loadEvaluations',
    );
    return res.evaluations ?? [];
  }
}

/** toApiError keeps the server's text when it sent one; otherwise `key` names the fallback. */
function toApiError(err: unknown, fallbackKey: string): ApiError {
  if (err instanceof HttpErrorResponse) {
    const status = err.status;
    let text = '';
    if (typeof err.error === 'string') text = err.error.trim();
    else if (err.error && typeof err.error === 'object' && 'error' in err.error) {
      text = String((err.error as { error: unknown }).error);
    }
    if (status === 401) return new ApiError(text, status, 'errors.loginRequired');
    if (status === 403) return new ApiError('', status, 'errors.forbidden');
    if (status === 0) return new ApiError(text, status, 'errors.network');
    return new ApiError(text, status, text ? undefined : fallbackKey);
  }
  const text = err instanceof Error ? err.message : '';
  return new ApiError(text, 0, text ? undefined : fallbackKey);
}
