import { useCallback, useEffect, useMemo, useState } from "react";
import {
  fetchRecommendation,
  fetchRecommendationEvaluations,
  fetchRecommendationSites,
  recomputeRecommendation,
} from "../../api";
import type {
  RecommendationHour,
  RecommendationResponse,
  RecommendationSite,
  SiteEvaluationRecord,
} from "../../types";

/**
 * RecommendationPanel shows tomorrow's battery advice for a battery that has
 * a recommendation configured on the control server (P-179), and the last
 * week of fact-vs-recommendation records. It is advice only: nothing here
 * changes the battery. The endpoints require login, so the panel is hidden in
 * the read-only mode.
 */

const EVALUATIONS_SHOWN = 7;

interface RecommendationPanelProps {
  agentId: string;
  batteryNames: string[];
}

export function RecommendationPanel({ agentId, batteryNames }: RecommendationPanelProps) {
  const [sites, setSites] = useState<RecommendationSite[]>([]);
  const [battery, setBattery] = useState<string>("");
  const [rec, setRec] = useState<RecommendationResponse | null>(null);
  const [evals, setEvals] = useState<SiteEvaluationRecord[]>([]);
  const [error, setError] = useState<string>();
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    let cancelled = false;
    fetchRecommendationSites()
      .then((all) => {
        if (cancelled) return;
        const mine = all.filter((s) => s.agent_id === agentId && batteryNames.includes(s.battery));
        setSites(mine);
        setBattery((cur) => (mine.some((s) => s.battery === cur) ? cur : mine[0]?.battery ?? ""));
      })
      .catch(() => {
        // No recommendations, or not logged in: the panel stays hidden.
        if (!cancelled) setSites([]);
      });
    return () => {
      cancelled = true;
    };
  }, [agentId, batteryNames]);

  const load = useCallback(async () => {
    if (!battery) return;
    try {
      const [r, e] = await Promise.all([
        fetchRecommendation(agentId, battery),
        fetchRecommendationEvaluations(agentId, battery),
      ]);
      setRec(r);
      setEvals(e.slice(0, EVALUATIONS_SHOWN));
      setError(undefined);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to load recommendation");
    }
  }, [agentId, battery]);

  useEffect(() => {
    load();
  }, [load]);

  const recompute = async () => {
    if (!battery) return;
    setBusy(true);
    try {
      setRec(await recomputeRecommendation(agentId, battery, rec?.date));
      setError(undefined);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Recompute failed");
    } finally {
      setBusy(false);
    }
  };

  if (!sites.length) return null;

  const payload = rec?.recommendation?.payload;

  return (
    <section className="card history-panel recommendation-panel">
      <div className="history-panel-header">
        <div className="history-panel-title">
          <h2>Recommendation{rec ? ` for ${rec.date}` : ""}</h2>
          <span className="history-panel-subtitle">
            Advice only — nothing is sent to the battery
            {payload ? ` · computed ${new Date(payload.computed_at).toLocaleString()}` : ""}
          </span>
        </div>
        <div className="history-panel-controls">
          {sites.length > 1 && (
            <select
              className="history-select"
              value={battery}
              onChange={(e) => setBattery(e.target.value)}
              aria-label="Battery"
            >
              {sites.map((s) => (
                <option key={s.battery} value={s.battery}>
                  {s.battery}
                </option>
              ))}
            </select>
          )}
          <button type="button" className="button-small" onClick={recompute} disabled={busy}>
            {busy ? "Computing…" : "Recompute"}
          </button>
        </div>
      </div>

      {error && <div className="config-error">{error}</div>}

      {rec && !payload && !error && (
        <p className="history-empty">
          Not computed yet. Tomorrow's prices are published around 13:00 CET; the server computes the
          advice in the evening.
        </p>
      )}

      {payload && (
        <>
          <ul className="recommendation-summary">
            {payload.summary.map((line) => (
              <li key={line}>{line}</li>
            ))}
          </ul>
          <div className="recommendation-facts">
            <span>
              Start SoC {payload.inputs.start_soc_pct.toFixed(0)}% ({payload.inputs.start_soc_source})
            </span>
            <span>
              Load {payload.inputs.load_mean_kwh.toFixed(0)} kWh (p{Math.round(payload.inputs.load_quantile * 100)}{" "}
              {payload.inputs.load_quantile_kwh.toFixed(0)}) from {payload.inputs.load_history_days} days
            </span>
            <span>PV {payload.inputs.pv_kwh.toFixed(0)} kWh</span>
            <span>Avg buy {payload.inputs.buy_avg_eur_kwh.toFixed(3)} €/kWh</span>
            {payload.night_charge.charge && payload.night_charge.effective_price_eur_kwh !== undefined && (
              <span>
                Night energy {payload.night_charge.effective_price_eur_kwh.toFixed(3)} vs covered hours{" "}
                {payload.night_charge.covered_price_eur_kwh?.toFixed(3)} €/kWh
              </span>
            )}
          </div>
          <HourBars hours={payload.hours} />
        </>
      )}

      {evals.length > 0 && <EvaluationTable evals={evals} />}
    </section>
  );
}

function HourBars({ hours }: { hours: RecommendationHour[] }) {
  const maxBuy = useMemo(() => Math.max(0.001, ...hours.map((h) => h.buy_eur_kwh)), [hours]);
  const maxKW = useMemo(() => Math.max(1, ...hours.map((h) => Math.max(h.load_kw, h.pv_kw))), [hours]);

  return (
    <div className="recommendation-bars" role="img" aria-label="Hourly price, load and PV">
      <div className="recommendation-bar-row">
        <span className="recommendation-bar-label">€/kWh</span>
        {hours.map((h) => (
          <div
            key={h.start}
            className="recommendation-bar-cell"
            title={`${h.local}:00 · ${h.buy_eur_kwh.toFixed(3)} €/kWh (P${h.period}) · threshold ${h.threshold_eur_kwh.toFixed(3)} · load ${h.load_kw.toFixed(1)} kW · PV ${h.pv_kw.toFixed(1)} kW · SoC ${h.soc_start_pct.toFixed(0)}%${h.hold ? " · hold" : ""}${h.charge ? " · grid charge" : ""}`}
          >
            <div
              className={`recommendation-bar price${h.hold ? " hold" : ""}${h.charge ? " charge" : ""}`}
              style={{ height: `${(h.buy_eur_kwh / maxBuy) * 100}%` }}
            />
          </div>
        ))}
      </div>
      <div className="recommendation-bar-row">
        <span className="recommendation-bar-label">kW</span>
        {hours.map((h) => (
          <div key={h.start} className="recommendation-bar-cell">
            <div className="recommendation-bar load" style={{ height: `${(h.load_kw / maxKW) * 100}%` }} />
            <div className="recommendation-bar pv" style={{ height: `${(h.pv_kw / maxKW) * 100}%` }} />
          </div>
        ))}
      </div>
      <div className="recommendation-bar-row axis">
        <span className="recommendation-bar-label" />
        {hours.map((h, i) => (
          <div key={h.start} className="recommendation-bar-cell">
            {i % 3 === 0 ? h.local : ""}
          </div>
        ))}
      </div>
      <div className="recommendation-legend">
        <span className="swatch price" /> price
        <span className="swatch hold" /> don't discharge
        <span className="swatch charge" /> grid charge
        <span className="swatch load" /> load
        <span className="swatch pv" /> PV
      </div>
    </div>
  );
}

function eur(v: number | null): string {
  return v === null ? "—" : v.toFixed(2);
}

function EvaluationTable({ evals }: { evals: SiteEvaluationRecord[] }) {
  return (
    <div className="recommendation-evals">
      <h3>Fact vs recommendation, € (adjusted for SoC change)</h3>
      <table>
        <thead>
          <tr>
            <th>Day</th>
            <th>Actual</th>
            <th>Self-consumption</th>
            <th>Recommended</th>
            <th>Optimum</th>
            <th>Data</th>
          </tr>
        </thead>
        <tbody>
          {evals.map((e) => (
            <tr key={e.date}>
              <td>{e.date}</td>
              <td>{eur(e.actual_eur)}</td>
              <td>{eur(e.self_eur)}</td>
              <td>{eur(e.recommended_eur)}</td>
              <td>{eur(e.optimal_eur)}</td>
              <td className={e.coverage < 0.95 ? "warn" : ""}>{Math.round(e.coverage * 100)}%</td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}
