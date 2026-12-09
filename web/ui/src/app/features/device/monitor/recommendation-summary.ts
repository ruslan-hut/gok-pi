import { RecommendationPayload } from '../../../core/types';
import { fmtDate, fmtEur, fmtNumber, fmtPct } from '../../../kit';

type Translate = (key: string, params?: Record<string, unknown>) => string;

/** Differences under half a cent read as no difference, as on the server. */
const EUR_EPS = 0.005;

/**
 * recommendationSummary is the advice in the UI language, built from the
 * structured fields; it says what the server's Russian `summary` says. Times
 * are in the site's zone.
 */
export function recommendationSummary(p: RecommendationPayload, locale: string, t: Translate): string[] {
  const k = (key: string, params?: Record<string, unknown>) => t(`monitor.rec.summary.${key}`, params);
  const n = (v: number | undefined, d = 0) => fmtNumber(locale, v, d);
  const eur = (v: number) => fmtEur(locale, Math.abs(v) < EUR_EPS ? 0 : v);
  const time = (v: string | undefined) => fmtDate(locale, v, 'time', p.timezone);
  const end = (v: string) => {
    const s = time(v);
    return /^0?0:00$/.test(s) ? '24:00' : s;
  };
  const out: string[] = [];

  const nc = p.night_charge;
  out.push(
    nc.charge
      ? k('charge', {
          pct: fmtPct(locale, nc.target_soc_pct),
          kwh: n(nc.grid_kwh),
          kw: n(nc.power_kw),
          from: time(nc.from),
          until: time(nc.until),
        })
      : k('noCharge'),
  );

  const hold = p.hold ?? [];
  if (hold.length === 0) {
    out.push(k('noHold'));
  } else {
    const windows = hold.map((w) =>
      k('holdWindow', { from: time(w.from), until: end(w.until), price: n(w.avg_buy_eur_kwh, 2) }),
    );
    out.push(k('hold', { windows: windows.join(', ') }));
  }

  let load = 0;
  let pv = 0;
  for (const h of p.hours) {
    load += h.load_kw;
    pv += h.pv_kw;
  }
  const diff = p.self.adjusted_eur - p.recommended.adjusted_eur;
  const verdict =
    diff >= EUR_EPS
      ? k('saving', { eur: eur(diff) })
      : diff <= -EUR_EPS
        ? k('costlier', { eur: eur(-diff) })
        : k('same');
  out.push(
    k('forecast', {
      load: n(load),
      pv: n(pv),
      rec: eur(p.recommended.adjusted_eur),
      self: eur(p.self.adjusted_eur),
      verdict,
    }),
  );
  return out;
}
