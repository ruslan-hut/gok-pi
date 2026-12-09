import { ChangeDetectionStrategy, Component, computed, effect, inject, input, linkedSignal, signal, untracked } from '@angular/core';
import { MatButtonModule } from '@angular/material/button';
import { MatFormFieldModule } from '@angular/material/form-field';
import { MatSelectModule } from '@angular/material/select';
import { MatTooltip } from '@angular/material/tooltip';
import { TranslatePipe } from '@ngx-translate/core';
import { Api } from '../../../core/api';
import { Auth } from '../../../core/auth';
import { Language } from '../../../core/language';
import { Notify } from '../../../core/notify';
import {
  RecommendationHour,
  RecommendationResponse,
  RecommendationSite,
  SiteEvaluationRecord,
} from '../../../core/types';
import { recommendationSummary } from './recommendation-summary';
import { Cell, DatePipe, GK_LOCALE, Icon, NumPipe, PctPipe, Table, TableColumn, Time, fmtDate, fmtNumber } from '../../../kit';

const EVALUATIONS_SHOWN = 7;

interface Bar {
  key: string;
  local: string;
  price: number;
  load: number;
  pv: number;
  hold: boolean;
  charge: boolean;
  title: string;
}

/**
 * Recommendation shows tomorrow's advice for a battery that has one configured
 * on the control server (P-179), and the last week of fact vs recommendation.
 * Advice only: nothing here reaches the battery. The endpoints need login.
 */
@Component({
  selector: 'gk-recommendation',
  imports: [
    MatButtonModule,
    MatFormFieldModule,
    MatSelectModule,
    MatTooltip,
    TranslatePipe,
    Table,
    Cell,
    PctPipe,
    NumPipe,
    DatePipe,
    Time,
    Icon,
  ],
  changeDetection: ChangeDetectionStrategy.OnPush,
  host: { '[class.card]': 'visible()' },
  templateUrl: './recommendation.html',
  styleUrl: './recommendation.css',
})
export class Recommendation {
  readonly agentId = input.required<string>();
  readonly batteryNames = input.required<readonly string[]>();

  protected readonly auth = inject(Auth);
  private readonly api = inject(Api);
  private readonly notify = inject(Notify);
  private readonly language = inject(Language);
  private readonly locale = inject(GK_LOCALE);

  protected readonly sites = signal<RecommendationSite[]>([]);
  protected readonly battery = linkedSignal<RecommendationSite[], string>({
    source: this.sites,
    computation: (sites, prev) =>
      prev && sites.some((s) => s.battery === prev.value) ? prev.value : (sites[0]?.battery ?? ''),
  });
  protected readonly rec = signal<RecommendationResponse | null>(null);
  protected readonly evals = signal<SiteEvaluationRecord[]>([]);
  protected readonly error = signal<string | null>(null);
  protected readonly busy = signal(false);

  protected readonly visible = computed(() => this.sites().length > 0);
  protected readonly payload = computed(() => this.rec()?.recommendation?.payload ?? null);

  protected readonly columns = computed<TableColumn[]>(() => {
    const t = (k: string) => this.language.t(`monitor.rec.${k}`);
    return [
      { key: 'date', label: t('day') },
      { key: 'actual_eur', label: t('actual'), unit: '€', numeric: true },
      { key: 'self_eur', label: t('self'), unit: '€', numeric: true },
      { key: 'recommended_eur', label: t('recommended'), unit: '€', numeric: true },
      { key: 'optimal_eur', label: t('optimal'), unit: '€', numeric: true },
      { key: 'coverage', label: t('data'), numeric: true },
    ];
  });
  protected readonly trackDate = (row: SiteEvaluationRecord) => row.date;

  protected readonly bars = computed<Bar[]>(() => {
    const hours = this.payload()?.hours ?? [];
    const maxBuy = Math.max(0.001, ...hours.map((h) => h.buy_eur_kwh));
    const maxKW = Math.max(1, ...hours.map((h) => Math.max(h.load_kw, h.pv_kw)));
    return hours.map((h) => ({
      key: h.start,
      local: h.local,
      price: (h.buy_eur_kwh / maxBuy) * 100,
      load: (h.load_kw / maxKW) * 100,
      pv: (h.pv_kw / maxKW) * 100,
      hold: h.hold,
      charge: h.charge,
      title: this.hourTitle(h),
    }));
  });

  protected readonly summary = computed(() => {
    const p = this.payload();
    return p ? recommendationSummary(p, this.locale(), (k, params) => this.language.t(k, params)) : [];
  });

  protected readonly facts = computed(() => {
    const p = this.payload();
    if (!p) return [];
    const l = this.locale();
    const n = (v: number | undefined, d = 0) => fmtNumber(l, v, d);
    const t = (k: string, params: Record<string, unknown>) => this.language.t(`monitor.rec.${k}`, params);
    const facts = [
      t('startSoc', { pct: n(p.inputs.start_soc_pct), source: p.inputs.start_soc_source }),
      t('load', {
        mean: n(p.inputs.load_mean_kwh),
        q: Math.round(p.inputs.load_quantile * 100),
        qv: n(p.inputs.load_quantile_kwh),
        days: p.inputs.load_history_days,
      }),
      t('pv', { kwh: n(p.inputs.pv_kwh) }),
      t('avgBuy', { price: n(p.inputs.buy_avg_eur_kwh, 3) }),
    ];
    if (p.night_charge.charge && p.night_charge.effective_price_eur_kwh !== undefined) {
      facts.push(
        t('night', {
          night: n(p.night_charge.effective_price_eur_kwh, 3),
          covered: n(p.night_charge.covered_price_eur_kwh, 3),
        }),
      );
    }
    return facts;
  });

  /** Joined so a fresh array with the same names does not refetch the sites. */
  private readonly namesKey = computed(() => this.batteryNames().join('\n'));
  private sitesSeq = 0;
  private loadSeq = 0;

  constructor() {
    effect(() => {
      const agentId = this.agentId();
      const key = this.namesKey();
      const loggedIn = this.auth.loggedIn();
      untracked(() => this.loadSites(agentId, key ? key.split('\n') : [], loggedIn));
    });
    effect(() => {
      const agentId = this.agentId();
      const battery = this.battery();
      untracked(() => this.load(agentId, battery));
    });
  }

  private async loadSites(agentId: string, names: readonly string[], loggedIn: boolean): Promise<void> {
    const id = ++this.sitesSeq;
    if (!loggedIn) {
      this.sites.set([]);
      return;
    }
    try {
      const all = await this.api.fetchRecommendationSites();
      if (id !== this.sitesSeq) return;
      this.sites.set(all.filter((s) => s.agent_id === agentId && names.includes(s.battery)));
    } catch {
      // No recommendations configured, or the session expired: nothing to show.
      if (id === this.sitesSeq) this.sites.set([]);
    }
  }

  private async load(agentId: string, battery: string): Promise<void> {
    const id = ++this.loadSeq;
    this.rec.set(null);
    this.evals.set([]);
    if (!battery) return;
    try {
      const [r, e] = await Promise.all([
        this.api.fetchRecommendation(agentId, battery),
        this.api.fetchRecommendationEvaluations(agentId, battery),
      ]);
      if (id !== this.loadSeq) return;
      this.rec.set(r);
      this.evals.set(e.slice(0, EVALUATIONS_SHOWN));
      this.error.set(null);
    } catch (err) {
      if (id === this.loadSeq) this.error.set(this.notify.errorText(err));
    }
  }

  protected async recompute(): Promise<void> {
    const agentId = this.agentId();
    const battery = this.battery();
    if (!battery) return;
    const id = ++this.loadSeq;
    const current = () => id === this.loadSeq && agentId === this.agentId() && battery === this.battery();
    this.busy.set(true);
    try {
      const r = await this.api.recomputeRecommendation(agentId, battery, this.rec()?.date);
      if (!current()) return;
      this.rec.set(r);
      this.error.set(null);
    } catch (err) {
      if (current()) this.error.set(this.notify.errorText(err));
    } finally {
      this.busy.set(false);
    }
  }

  protected dateLabel(date: string): string {
    return fmtDate(this.locale(), `${date}T12:00:00`, 'weekday');
  }

  private hourTitle(h: RecommendationHour): string {
    const l = this.locale();
    const n = (v: number, d: number) => fmtNumber(l, v, d);
    const parts = [
      `${h.local}:00`,
      `${n(h.buy_eur_kwh, 3)} €/kWh (P${h.period})`,
      this.language.t('monitor.rec.threshold', { v: n(h.threshold_eur_kwh, 3) }),
      this.language.t('monitor.rec.hourLoad', { v: n(h.load_kw, 1) }),
      `PV ${n(h.pv_kw, 1)} kW`,
      `SoC ${n(h.soc_start_pct, 0)}%`,
    ];
    if (h.hold) parts.push(this.language.t('monitor.rec.hold'));
    if (h.charge) parts.push(this.language.t('monitor.rec.gridCharge'));
    return parts.join(' · ');
  }
}
