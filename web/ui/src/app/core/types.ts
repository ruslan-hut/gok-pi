export interface AgentDescriptor {
  id: string;
  env: string;
  hostname: string;
  version: string;
}

export interface TelemetrySnapshot {
  name: string;
  rsoc: number;
  usoc: number;
  remaining_capacity_wh: number;
  consumption_w: number;
  pac_total_w: number;
  production_w?: number;
  grid_feed_in_w?: number;
  battery_discharging: boolean;
  battery_discharging_set: boolean;
  battery_charging?: boolean;
  battery_charging_set?: boolean;
  operating_mode: string;
  operating_mode_set: boolean;
  status: string;
  // Why the battery runs outside its schedule: "charger" for an EV charging
  // session, "manual" for an operator command, absent when schedule-driven.
  override_source?: string;
  override_direction?: string;
  updated_at: string;
  /** Alarms the battery's own equipment reports (Huawei); null or absent when not read. */
  alarms?: VendorAlarm[] | null;
}

/** VendorAlarm is one active alarm of the battery's equipment. */
export interface VendorAlarm {
  /** "SmartLogger", "ESS 5". */
  device: string;
  /** Vendor alarm ID, with the sub-ID where there is one: "1100-5". */
  code: string;
  /** major | minor | warning; absent when the vendor table gives none. */
  level?: string;
  name: string;
}

/** SiteEvent is one stored event: a vendor alarm or a fault the server observed. */
export interface SiteEvent {
  id: number;
  agent_id: string;
  battery?: string;
  /** vendor_alarm | battery_unreachable | telemetry_stalled | agent_offline */
  kind: string;
  detail?: string;
  device?: string;
  code?: string;
  level?: string;
  started_at: string;
  ended_at: string | null;
}

/** ChargerLink maps an evsys charging location to one battery on one agent. */
export interface ChargerLink {
  name: string;
  enabled: boolean;
  location_id: string;
  charge_point_ids: string[];
  agent_id: string;
  battery_name: string;
  power_limit: number;
  soc_limit: number;
  max_duration_min: number;
}

/** ChargerSession is an EV charging session currently driving a discharge. */
export interface ChargerSession {
  key: string;
  link_name: string;
  agent_id: string;
  battery_name: string;
  location_id: string;
  charge_point_id: string;
  connector_id: number;
  transaction_id: number;
  id_tag: string;
  username: string;
  started_at: string;
  power_limit: number;
  soc_limit: number;
  max_duration_min: number;
}

export interface AgentSummary {
  agent: AgentDescriptor;
  last_seen: string;
  // last_seen is refreshed by the agent's 30s heartbeat as well, so it cannot
  // tell a healthy agent from one whose telemetry stopped. These three describe
  // the telemetry stream on its own.
  last_telemetry_at?: string;
  telemetry_frames?: number;
  telemetry_stalled?: boolean;
  // The agent's own view of its uplink, from its last heartbeat. Where
  // telemetry_stalled says the server is receiving nothing, this says whether the
  // agent is holding telemetry it cannot deliver — the two have different fixes.
  spool?: AgentSpoolHealth;
  // Health of the device the agent runs on, from its last heartbeat. Absent on
  // hosts that are not a Raspberry Pi and on agents that predate the field.
  board?: AgentBoardHealth;
  telemetry: Record<string, TelemetrySnapshot>;
  schedule_goal_reached?: Record<string, string>;
  // false for an agent the server knows but is not connected to; last_seen is
  // then when it was last heard from. Absent from servers before P-195.
  connected?: boolean;
}

/** AgentDeleted is what DELETE /api/agents/{id} removed with the agent. */
export interface AgentDeleted {
  agent_id: string;
  config: boolean;
  charger_links: number;
}

/**
 * AgentSpoolHealth is the agent's durable telemetry buffer as of its last
 * heartbeat. pending is normally a handful of snapshots in flight;
 * oldest_undelivered_age_sec is the one that matters — telemetry is flushed
 * within seconds of being recorded, so a backlog measured in minutes means the
 * uplink has stopped draining.
 */
export interface AgentSpoolHealth {
  pending: number;
  oldest_undelivered_age_sec?: number;
  appended: number;
  delivered: number;
  flush_errors?: number;
  last_delivery_at?: string;
  last_error?: string;
}

/**
 * AgentBoardHealth is the SoC temperature and the Raspberry Pi firmware's
 * throttling flags (vcgencmd get_throttled). The plain flags are the current
 * state; the *_occurred ones say the condition has happened since boot.
 */
export interface AgentBoardHealth {
  temp_c?: number;
  throttled?: {
    raw: number;
    under_voltage: boolean;
    freq_capped: boolean;
    throttled: boolean;
    soft_temp_limit: boolean;
    under_voltage_occurred: boolean;
    freq_capped_occurred: boolean;
    throttled_occurred: boolean;
    soft_temp_limit_occurred: boolean;
  };
}

/**
 * TelemetryPoint is one minute of recorded history for a battery. samples is how
 * many frames the agent actually delivered for that minute — six is a complete
 * minute at the 10s poll interval, so a lower count marks telemetry that was lost
 * rather than a battery that was idle.
 */
export interface TelemetryPoint {
  agent_id: string;
  battery_name: string;
  bucket: string;
  usoc: number;
  rsoc: number;
  remaining_capacity_wh: number;
  consumption_avg_w: number;
  consumption_max_w: number;
  pac_avg_w: number;
  pac_min_w: number;
  pac_max_w: number;
  production_avg_w?: number;
  grid_avg_w?: number;
  grid_min_w?: number;
  grid_max_w?: number;
  operating_mode: string;
  samples: number;
}

export interface HistoryResponse {
  points: TelemetryPoint[];
  since: string;
  until?: string;
}

// The control server never sends a stored battery token: it sends this mask. A
// config saved with the mask (or an empty token) keeps the stored token.
export const TOKEN_MASK = "********";

export interface BatteryConfig {
  name: string;
  driver?: string;
  url: string;
  token: string;
  enabled: boolean;
  auto_schedule?: boolean;
  capacity_limit: number;
  power_limit?: number;  // Default power limit in W (used when no schedule is active)
  soc_limit?: number;    // Default SoC limit in % (used when no schedule is active)
}

export interface ScheduleConfig {
  name?: string;
  type?: string; // "charge" or "discharge" (defaults to "discharge")
  start_time: string;
  stop_time: string;
  battery_name: string;
  enabled: boolean;
  power_limit: number;
  soc_limit: number;
  run_once?: boolean;
  goal_reached_time?: string; // ISO timestamp, set when run_once goal is reached
}

/** One address and the deliveries it is subscribed to. */
export interface EmailRecipient {
  address: string;
  daily: boolean;
  weekly: boolean;
  monthly: boolean;
  /** Offline and recovery notices — opted into separately from the reports. */
  alerts: boolean;
}

export interface EmailReportsConfig {
  enabled: boolean;
  recipients: EmailRecipient[];
  send_hour: number;
  /** Legacy agent-wide report switches; the server keeps them only to migrate
   *  older stored configs and no longer consults them when sending. */
  daily?: boolean;
  weekly?: boolean;
  monthly?: boolean;
}

export interface AgentConfig {
  device_name?: string;
  env?: string;
  timezone?: string;
  revision: number;
  updated_at: string;
  batteries: BatteryConfig[];
  schedules: ScheduleConfig[];
  email_reports?: EmailReportsConfig | null;
}

export interface EmailProviderStatus {
  enabled: boolean;
  configured: boolean;
  sender?: string;
}

export interface AgentsSnapshotMessage {
  type: "agents.snapshot";
  agents: AgentSummary[];
}

export interface AgentTelemetryMessage {
  type: "agent.telemetry";
  agent_id: string;
  snapshot: TelemetrySnapshot;
}

export interface AgentSummaryMessage {
  type: "agent.summary";
  agent: AgentSummary;
}

export interface AgentRemovedMessage {
  type: "agent.removed";
  agent_id: string;
}

export interface ConfigUpdatedMessage {
  type: "config.updated";
  agent_id: string;
  config: AgentConfig;
  sent_at: string;
  message: string;
}

export type DashboardMessage =
  | AgentsSnapshotMessage
  | AgentTelemetryMessage
  | AgentSummaryMessage
  | AgentRemovedMessage
  | ConfigUpdatedMessage;

// Electricity prices types

export interface HourlyPrice {
  datetime: string;
  hour: number;
  price_eur_mwh: number;
}

export interface ScheduleWindow {
  start_hour: number;
  end_hour: number;
  avg_price_eur_mwh: number;
}

export interface DaySchedule {
  charge_windows: ScheduleWindow[] | null;
  discharge_windows: ScheduleWindow[] | null;
}

export interface PriceStats {
  min_price_eur_mwh: number;
  max_price_eur_mwh: number;
  avg_price_eur_mwh: number;
  low_eur_mwh: number;         // low percentile threshold — charge below this
  high_eur_mwh: number;        // high percentile threshold — discharge above this
  charge_percentile: number;   // e.g. 20 (means P20)
  discharge_percentile: number; // e.g. 80 (means P80)
}

export interface DayData {
  date: string;
  prices: HourlyPrice[];
  schedule: DaySchedule;
  stats: PriceStats;
}

export interface PriceLimits {
  charge_limit_eur_mwh: number;    // max price to allow charging; 0 = no limit
  discharge_limit_eur_mwh: number; // min price to allow discharging; 0 = no limit
}

export interface PricesState {
  today: DayData | null;
  tomorrow: DayData | null;
  last_updated: string;
  last_error?: string;
  next_update: string;
  /** Present only for a signed-in session: the limits are an operator setting. */
  price_limits?: PriceLimits;
}

// Dashboard UI types

export type AgentSummaryWithDeviceName = AgentSummary & {
  device_name?: string;
};

export type AgentsMap = Record<string, AgentSummaryWithDeviceName>;

export interface CommandState {
  power: number;
  powerLimit: number;
  socLimit: number;
}




// Database stats types

export interface DBStats {
  file_size_bytes: number;
  total_sessions: number;
  open_sessions: number;
  oldest_session?: string;
  newest_session?: string;
}

export interface AgentDBStats {
  agent_id: string;
  total_sessions: number;
  charge_sessions: number;
  discharge_sessions: number;
  total_energy_wh: number;
  net_cost_eur: number;
}

export interface DBStatsResponse {
  stats: DBStats | null;
  agents: AgentDBStats[];
}

// Charging session types

export interface SessionRecord {
  id: number;
  battery_name: string;
  agent_id: string;
  type: "charge" | "discharge";
  started_at: string;
  ended_at?: string;
  duration_seconds?: number;
  energy_wh: number;
  avg_power_w: number;
  peak_power_w: number;
  soc_start: number;
  soc_end: number;
  avg_price_eur_mwh: number;
  cost_eur: number;
  samples: number;
}

export interface BatterySummary {
  battery_name: string;
  charge_energy_wh: number;
  charge_cost_eur: number;
  discharge_energy_wh: number;
  discharge_cost_eur: number;
  net_cost_eur: number;
  active_charge: boolean;
  active_discharge: boolean;
}

export interface SessionsResponse {
  summaries: BatterySummary[];
  sessions: SessionRecord[];
}

// Database inspector types

export interface DBRecordsQuery {
  agent_id?: string;
  type?: string;
  date_from?: string;
  date_to?: string;
  status?: string;
  limit?: number;
  offset?: number;
}

export interface DBRecordsResponse {
  records: SessionRecord[];
  total: number;
  limit: number;
  offset: number;
  agents: string[];
}

// Battery scan: the agent sweeps an address range looking for its battery, so an
// operator can tell "the battery moved to a new DHCP lease" from "the battery is
// off the air". Mirrors wsclient.BatteryScanResult and netscan.Result.

export interface BatteryScanRequest {
  battery?: string;
  range?: string;
  port?: number;
}

export interface BatteryScanEntry {
  address: string;
  port_open: boolean;
  battery: boolean;
  detail?: string;
  latency_ms?: number;
}

export interface BatteryScanResult {
  battery: string;
  configured_url?: string;
  range: string;
  port: number;
  results: BatteryScanEntry[];
  scanned: number;
  responded: number;
  found: number;
  elapsed_ms: number;
  truncated?: boolean;
}

/** Site recommendation (P-179): advice only, see doc/site-recommendation.md. */
export interface RecommendationSite {
  agent_id: string;
  battery: string;
  timezone: string;
  tomorrow: string;
}

export interface RecommendationScenario {
  import_kwh: number;
  export_kwh: number;
  discharge_kwh: number;
  grid_charge_kwh: number;
  start_soc_kwh: number;
  end_soc_kwh: number;
  total_eur: number;
  /** Cost corrected for the SoC left at the end of the day; compare these. */
  adjusted_eur: number;
}

export interface RecommendationHour {
  start: string;
  local: string;
  period: number;
  spot_eur_mwh: number;
  buy_eur_kwh: number;
  load_kw: number;
  load_mean_kw: number;
  load_quantile_kw: number;
  pv_kw: number;
  soc_start_pct: number;
  battery_kwh: number;
  grid_kwh: number;
  grid_charge_kwh: number;
  threshold_eur_kwh: number;
  hold: boolean;
  charge: boolean;
}

export interface RecommendationPayload {
  date: string;
  timezone: string;
  computed_at: string;
  /** The advice in Russian; the UI builds its own text from the fields below. */
  summary: string[];
  inputs: {
    start_soc_pct: number;
    start_soc_source: string;
    load_mean_kwh: number;
    load_quantile_kwh: number;
    load_quantile: number;
    load_history_days: number;
    hours_without_load_history: number;
    pv_kwh: number;
    pv_source: string;
    spot_avg_eur_mwh: number;
    buy_avg_eur_kwh: number;
    lookahead_prices: string;
  };
  night_charge: {
    charge: boolean;
    target_soc_pct?: number;
    grid_kwh?: number;
    power_kw?: number;
    from?: string;
    until?: string;
    effective_price_eur_kwh?: number;
    covered_price_eur_kwh?: number;
    deficit_kwh: number;
  };
  /** Hours not to discharge; older records may lack it. */
  hold?: { from: string; until: string; avg_buy_eur_kwh: number }[];
  self: RecommendationScenario;
  recommended: RecommendationScenario;
  hours: RecommendationHour[];
}

export interface SiteRecommendationRecord {
  date: string;
  computed_at: string;
  summary: string;
  payload: RecommendationPayload;
}

export interface RecommendationResponse {
  date: string;
  recommendation: SiteRecommendationRecord | null;
}

export interface SiteEvaluationRecord {
  date: string;
  computed_at: string;
  actual_eur: number;
  self_eur: number;
  recommended_eur: number | null;
  optimal_eur: number;
  coverage: number;
}
