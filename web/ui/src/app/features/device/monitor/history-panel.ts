import { ChangeDetectionStrategy, Component, DestroyRef, computed, effect, inject, input, linkedSignal, signal, untracked } from '@angular/core';
import { MatFormFieldModule } from '@angular/material/form-field';
import { MatSelectModule } from '@angular/material/select';
import { TranslatePipe } from '@ngx-translate/core';
import { Api } from '../../../core/api';
import { Language } from '../../../core/language';
import { Notify } from '../../../core/notify';
import { TelemetryPoint } from '../../../core/types';
import { GK_LOCALE, Segmented, SegmentOption, fmtDuration, fmtPct } from '../../../kit';
import { HistoryChart } from './history-chart';

const RANGES = [6, 24, 72, 168] as const;
const REFRESH_MS = 60 * 1000;

/**
 * minSpanForVerdictMin is how much history is needed before the panel calls a
 * window complete or incomplete; below it one partial minute would swing it.
 */
const minSpanForVerdictMin = 30;

interface HistoryStats {
  spanMinutes: number;
  deliveredPct: number;
  missingMinutes: number;
}

/**
 * summarize measures delivered telemetry between the first and last recorded
 * minute, not across the selected window, so a server that has recorded for a
 * day does not report the rest of a 7-day window as loss. Six frames is a
 * complete minute at the agent's 10 s poll.
 */
function summarize(points: readonly TelemetryPoint[]): HistoryStats | null {
  if (!points.length) return null;
  const first = new Date(points[0].bucket).getTime();
  const last = new Date(points[points.length - 1].bucket).getTime();
  if (Number.isNaN(first) || Number.isNaN(last) || last < first) return null;
  const expectedMinutes = Math.round((last - first) / 60_000) + 1;
  const expected = expectedMinutes * 6;
  const received = points.reduce((sum, p) => sum + Math.min(p.samples, 6), 0);
  return {
    spanMinutes: expectedMinutes,
    deliveredPct: Math.min((received / expected) * 100, 100),
    missingMinutes: Math.round((expected - received) / 6),
  };
}

/** HistoryPanel is the battery one step back in time: recorded telemetry over a window. */
@Component({
  selector: 'gk-history-panel',
  imports: [MatFormFieldModule, MatSelectModule, TranslatePipe, Segmented, HistoryChart],
  changeDetection: ChangeDetectionStrategy.OnPush,
  templateUrl: './history-panel.html',
  styleUrl: './history-panel.css',
})
export class HistoryPanel {
  readonly agentId = input.required<string>();
  readonly batteryNames = input.required<readonly string[]>();

  private readonly api = inject(Api);
  private readonly notify = inject(Notify);
  private readonly language = inject(Language);
  private readonly locale = inject(GK_LOCALE);

  protected readonly hours = signal<number>(24);
  /** A battery dropped from config must not leave the panel asking for it. */
  protected readonly battery = linkedSignal<readonly string[], string>({
    source: this.batteryNames,
    computation: (names, prev) => (prev && names.includes(prev.value) ? prev.value : (names[0] ?? '')),
  });
  protected readonly points = signal<readonly TelemetryPoint[]>([]);
  protected readonly loading = signal(false);
  protected readonly loadedOnce = signal(false);
  protected readonly error = signal<string | null>(null);
  /** The window is pinned per load so the axis does not drift between refreshes. */
  protected readonly bounds = signal({ from: Date.now() - 24 * 3600_000, to: Date.now() });

  protected readonly ranges = computed<SegmentOption<number>[]>(() =>
    RANGES.map((h) => ({ value: h, label: this.language.t(`monitor.history.range${h}`) })),
  );

  protected readonly subtitle = computed(() => {
    const s = summarize(this.points());
    if (!s) return null;
    if (s.spanMinutes < minSpanForVerdictMin) {
      return { warn: false, text: this.language.t('monitor.history.recordedSoFar', { span: fmtDuration(s.spanMinutes * 60) }) };
    }
    if (s.missingMinutes > 0) {
      return {
        warn: true,
        text: this.language.t('monitor.history.missing', {
          span: fmtDuration(s.missingMinutes * 60),
          pct: fmtPct(this.locale(), s.deliveredPct),
        }),
      };
    }
    return { warn: false, text: this.language.t('monitor.history.complete') };
  });

  constructor() {
    let timer: ReturnType<typeof setInterval> | undefined;
    effect(() => {
      const agentId = this.agentId();
      const battery = this.battery();
      const hours = this.hours();
      untracked(() => {
        clearInterval(timer);
        this.load(agentId, battery, hours);
        timer = setInterval(() => this.load(agentId, battery, hours), REFRESH_MS);
      });
    });
    inject(DestroyRef).onDestroy(() => clearInterval(timer));
  }

  private seq = 0;

  private async load(agentId: string, battery: string, hours: number): Promise<void> {
    if (!agentId || !battery) return;
    const id = ++this.seq;
    const stale = () => id !== this.seq || agentId !== this.agentId() || battery !== this.battery() || hours !== this.hours();
    this.loading.set(true);
    try {
      const res = await this.api.fetchHistory({ agentId, battery, hours });
      if (stale()) return;
      const to = Date.now();
      this.points.set(res.points ?? []);
      this.bounds.set({ from: to - hours * 3600_000, to });
      this.error.set(null);
      this.loadedOnce.set(true);
    } catch (err) {
      if (!stale()) this.error.set(this.notify.errorText(err));
    } finally {
      if (id === this.seq) this.loading.set(false);
    }
  }

  protected setHours(h: number | undefined): void {
    if (h) this.hours.set(h);
  }
}
