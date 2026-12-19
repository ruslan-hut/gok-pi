# Huawei LUNA2000B Integration (Modbus-TCP)

Support for Huawei LUNA2000B C&I energy storage systems, reached over Modbus-TCP.
Status: **reading works on the real site; gok does not write, by decision.**
Stage 4 tests (2026-12-18/19) showed that 40381 dispatch works but the plant
cannot be returned to self-consumption over Modbus, only in the web UI. The site
stays on the logger's own TOU mode with no writes from gok; see
[the decision](#decision-2026-12-19-tou-no-writes-from-gok). A read-only agent
driver exists (2026-11-03) and has only run against the simulator. Modbus TCP is
enabled on the SmartLogger, both ESS units answer, and the cabinet point table is
validated against them (2026-09-15). The SmartLogger's own interface document
arrived on 2026-09-24. It gives a plant-level ESS dispatch register at unit 0, so
dispatch no longer has to go to each cabinet. The logger and meter tables were
validated on site on 2026-09-28 (stage 2b), and the same day the write path was
proven at unit 0 without changing anything (stage 3).

Source documents, both in `huawei/`:

| Document | Issue | Covers | Cited as |
|---|---|---|---|
| `LUNA2000B ESS Modbus Port Definitions.pdf` | 01 (2025-09-10) | each ESS cabinet (units 5, 6) | §n, *table 3-n* |
| `SmartLogger V300R024C10 ModBus Interface Definitions.pdf` | 54 (2026-02-26) | the logger (unit 0), power meter, device list | **SL** §n, *SL table 2-n* |

The site logger runs V300R024C10SPC161, which is the release that document covers.

```
gok agent ──Modbus-TCP:502──▶ SmartLogger 10.0.80.91 ──▶ unit 5  ESS LUNA2000B-V2
   (master)                    (unit 0)                ──▶ unit 6  ESS LUNA2000B-V2
                                  │                    ──▶ unit 2  Inverter SUN2000-50KTL-M3
                                  │                    ──▶ unit 3  PowerMeter
                                  └─ plant-level ESS dispatch: 40381 / 40383 (SL §3.7, §3.8)
```

## Target site

| | |
|---|---|
| Plant | Electrolinera_Pedernoso (EV charging station) |
| Logger | SmartLogger, serial `102597484606`, `10.0.80.91` |
| ESS | `ESS(Net.8.129)`, `ESS(Net.8.130)`: 2 × 215 kWh = 430.080 kWh nominal |
| Also on the logger | `Inverter(COM1-1)` (50 kW PV), `Meter-AM0010259748…` |
| External | `87.247.129.133:27250` → `10.0.80.91:27250` (NAT rule) |
| Access | VPN, routed; laptop lands on `10.0.80.155` or `10.0.80.154` (both whitelisted) |
| State | In production service, cycling daily |

PV (SUN2000) and storage (LUNA2000B with its own PCS) are separate AC-connected
devices, so the site is **AC-coupled**. That matters because the logger's
separate PV and ESS dispatch ports only work on AC-coupled arrays (SL §3.5–3.10).

Being an EV charging station, this site is a natural fit for the existing
charger↔battery links. See [evsys-integration.md](evsys-integration.md).

## Site bring-up, 2026-09-15

### Logger configuration now in place

Changed in the SmartLogger UI, **Ajustes → Parámetros de comunicación → Modbus TCP**:

- Modbus TCP enabled (it was disabled: `:502` answered with an immediate TCP RST).
- **Modo de dirección: dirección lógica.** In communication-address mode only the
  RS485 devices (inverter 1, meter 11) had unit IDs. The ESS cabinets are
  network-attached and did not answer at any unit ID from 1 to 247. Logical-address
  mode gives them **5 and 6**, and it also renumbers the RS485 devices: the
  inverter is now **2** and the meter **3** (unit 11 answers `0x04`; confirmed
  2026-09-28).

Logger firmware `V300R024C10SPC161`. No TLS was needed.

### Device list (unit 0, `0x2B`/`0x0E` code 3)

| Unit | Model | Software | ESN |
|---|---|---|---|
| 0 | Smart Logger | V300R024C10SPC161 | 102597484606 |
| 2 | SUN2000-50KTL-M3 | V200R023C00SPC125 | ES2320029926 |
| 3 | PowerMeter | V100R001C01AM001 | AM00102597484606 |
| 5 | LUNA2000B-V2 | V200R024C00SPC400 | BT2610479858 |
| 6 | LUNA2000B-V2 | V200R024C00SPC400 | BT2610378535 |

On 2026-09-15 the device list reported device ID 0 for both cabinets and the old
RS485 addresses (1, 11) for the inverter and meter. On 2026-09-28 it reported the
logical addresses shown above, which also settles which ESN is which unit: **unit 5 =
BT2610479858, unit 6 = BT2610378535**. The meter answers at unit 3; unit 11 now
returns `0x04`.

The logger's device-list responses do three unusual things, all handled in
`internal/modbus`:

- It sets the object count to the size of the whole list but sends only one
  object per response.
- It sends object 0x87 as a binary integer. That matches SL table 4-12, which
  types 0x87 as `int`, but most readers would expect text.
- It pads descriptions beyond the frame limit. The logger document itself puts
  that limit at 256 bytes (SL §4.2.2).

### Point table validated

`essprobe dump -all` on units 5 and 6: **92 of 92 registers read, none failed**,
every value plausible. `RatedCapacity` reads **215.04 kWh** on each, and
2 × 215.04 = 430.08 kWh is exactly the nominal capacity FusionSolar shows.
Pmax / RPmax read ±140.4 kW; charge cut-off 100 %, discharge cut-off 5 %;
working mode PQ; no alarms raised on either unit.

### Sign conventions confirmed

Sampled read-only every 30 s for 4 minutes, midday, both units charging from PV:
control SOC rose 92.0 → 92.6 %, *energy charged today* grew 1.36 kWh (≈ 20.4 kW,
matching the measured power) while *energy discharged today* stayed flat.

| Register | While charging | Convention |
|---|---|---|
| 30417 Charge/Discharge power | +20 kW | battery side: **positive = charge** |
| 32037 Rack current | +24.6 A | positive = charge |
| 32986 Active power | −20.4 kW | AC side: **negative = charge** |
| 42913 Active power (%) | −14.5 % | **negative = charge** |

The two conventions are opposite: 30417 is measured at the battery, while 32986
and the setpoints are measured at the AC terminal. `42913 × 42936 / 100`
reproduces 32986 to within 0.1 kW (−14.58 % × 140.4 kW = −20.47 kW), so the %
setpoint uses the AC-side convention too.

The logger document states the same AC-side convention for its own dispatch
registers: 40383 "a negative value indicates charging", 40420 negative means
"supplied from the power grid", and 40412 gives the maximum charge power "(negative
value)".

### The dispatcher is the SmartLogger, via 42913

On both units `42915` (kW setpoint) reads 0, while `42913` (active power %) holds
the live dispatch and moves between samples (−14.45 … −14.61 %, 30 s apart).
Work status is `0x0204 Running: limited power`. So the SmartLogger runs a
continuous control loop and commands the cabinets through the **percentage**
register against a 140.4 kW baseline, not the kW register. Anything we write to
either cabinet register will be overwritten on the logger's next cycle.

### SmartLogger control configuration (read, not changed)

Read from the logger web UI on 2026-09-15; nothing was submitted.

| Page | Setting | Value |
|---|---|---|
| Power Adjustment → Active Power Control | Active power control mode | **Export Limitation (kW)** |
| | Start control / meter direction / limitation mode | Yes / Positive / Total power |
| | Maximum grid feed-in power | 99 kW |
| | Power lowering adjustment period / protection time / raising threshold | 0.5 s / 3.0 s / 5 kW |
| | PV / PCS power limit upon communication failure | 0 % / 0 % |
| Battery Settings | Working mode | **Maximum self-consumption** |
| | Grid active power threshold during discharge / deadband | 100 W / 35 W |
| | Scheduling mode | Maximize energy |
| | Array end-of-charge / end-of-discharge SOC | 100 % / 5 % |
| Battery Settings → Capacity Control | Peak shaving / power boost limit | No control / No control |
| Microgrid Control | MGCC mode | Disable |
| Comm. Param. → Modbus TCP | Link setting | Enable (Limited): `10.0.80.155`, `10.0.80.154` |
| | Address mode / logger address / fast scheduling | Logical address / 0 / Disable |
| | Communication abnormality detection time | 3.0 s |
| | Protection upon PPC communication error | Disable |
| Status bar | AI control | Disabled |

Feature Parameters and Other Parameters hold nothing dispatch-related.

**What the logger is doing:** holding grid exchange at about zero. PV surplus
charges the ESS and the ESS covers site load. The overview read PV 40.3 kW,
battery −39.3 kW, load 1.1 kW, grid 0.1 kW. 42913 on each cabinet is the output
of that loop.

**Modes the logger offers:**

- Active power control mode: No limit · DI active scheduling · Percentage
  fixed-value limitation (open loop) · **Remote communication scheduling** ·
  Export Limitation (kW) · Remote output control
- Battery working mode: No control · Maximum self-consumption · TOU ·
  **Charge/Discharge based on grid dispatch** · TOU (fixed power) · Custom

According to the working-mode help text, *No control* is for on-site commissioning
only. AI energy management, when enabled, overrides the local working mode, and
power-limited grid connection cannot be combined with TOU fixed power.

## SmartLogger register interface (unit 0)

Received 2026-09-24. All addresses are at **unit 0**, where "the logic device ID
is fixed to 0" (SL §2.1). The encoding matches the cabinet document: literal PDU
addresses, big-endian, and the high word first for 32-bit values. The logger
supports function codes `0x03`, `0x06`, `0x10` and `0x2B` (SL §4.3.2). An RW register
"will be retained until updated the next time" (SL §2).

### ESS dispatch

| Register | Signal | Type, gain | Range / notes |
|---|---|---|---|
| **40381** | **Active ESS power, fixed value** | RW I32, gain 10 → wire in 0.1 kW | ±total rated PCS power (40398). **Out-of-range values are silently not executed.** The logger spreads it by percentage over all PCSs (SL §3.7) |
| 40383 | Active ESS power, percentage | RW I16, gain 10 → 0.1 % | [−100.0, 100.0], **negative = charge**, reference = 40398 (SL §3.8) |
| 40420 | Active power, fixed value (PV + ESS together) | RW I32, gain 10 | negative = from grid. Not needed while ESS and PV have separate ports |
| 40428 | Active power, percentage (PV + ESS) | RW I16, gain 10 | [−100, 100] |
| 40378 / 40380 | PV active power, fixed / % | RW U32 g10 / U16 g10 | PV curtailment. Not ours to touch |
| 40430 | Active power, **highest priority** | RW I32, **gain 1000** | "only for the source control terminal", blocks every other active-power port; `0x7FFFFFFF` releases it; 40578 bit 0 reports it active. **Do not use.** |
| 42470 / 42471 | Array end-of-charge / end-of-discharge SOC | RW U16, gain 1 | [90, 100] / [0, 15]. The UI's 100 % / 5 % |
| 40198 / 40199 | ESS shutdown / startup | WO U16 | value 0 only. Not for normal dispatch |

The sign of **40381** is not written down. Its symmetric range, the explicit
convention of 40383 and 40420, and the cabinets' 42913 all point to negative =
charge. Confirmed by the first writes (2026-12-18): negative = charge,
positive = discharge (open question 4).

### Mode, protection and status

| Register | Signal | Notes |
|---|---|---|
| 40737 | Active power control mode (RO) | 0 no restriction · 1 DI · 3 % open loop · **4 remote communication scheduling** · **6 grid connection with limited power (kW)**, i.e. today's Export Limitation · 200 remote output control · 65534 no scheduling |
| **41889** | ActivePowerControlMethod (**RW**) | No enum or range given. Presumably the same values as 40737, which would let us switch the active power control mode over Modbus. Unverified |
| 40738 / 40802 | Active power scheduling target, kW g10 / % | RO readback of what the logger is dispatching |
| 40578 | Status information | bit 0: 40430 override active |
| **42256** | Battery working mode (U16, **not in the current document**) | Found by scan 2026-12-19: **2** in *Maximum self-consumption*, **5** in *TOU*, following the web UI; Huawei's storage working-mode enum (2 maximise self-consumption, 5 TOU LUNA2000). Readable. **6** after the first 40381 write (T4, 2026-12-19): undocumented, apparently remote/dispatch control. **Writing it has no effect:** 42256 = 2 was accepted without an exception but read back 6 at once and stayed 6; only the web UI brought it back to 2 |
| 41947 / 41948 / 41949 | Shut down array on comm timeout / detection time [60, 1800] s / start up on recovery | RW. A heavy shutdown protection, separate from the 3.0 s UI timer |
| 42454 | PPC communication status | bit 0: 1 = abnormal |
| 50000–50007 | Alarm words 1–8 | SL table 2-2. Alarm 1100 sub-ID 5 (50000 bit 4): no or invalid dispatch commands arriving while in remote communication scheduling |

**Not in the document:** battery working mode, TOU schedule, capacity control
and the "PCS power limit upon communication failure" setting. The last *Working
mode* register (42256) was deleted in issue 45. So a switch of the battery
working mode (self-consumption ↔ grid dispatch) can **only be done in the web
UI** as far as the document goes. The 2026-12-19 scan found 42256 still
following the UI's battery working mode (row above), but a Modbus write there
does not switch it ([T4](#t4-42256-as-the-rollback-2026-12-19)): the switch
back is UI-only in practice too.

### Plant-level telemetry

Enough to run a whole-site driver from unit 0 alone:

| Register | Signal | Type, gain | Expected on this site |
|---|---|---|---|
| 40515 / 40527 | SOC (plant) / array actual SOC | U16, gain 10 | ≈ mean of the cabinets' SOC |
| 40516 | SOH | U16, gain 10 | |
| 40484 | Rated ESS capacity | U32, gain 1000, kWh | **430.08**, the unit-0 equivalent of the RatedCapacity check |
| 40480 / 40482 | Chargeable / dischargeable energy | U32, gain 1000, kWh | |
| 40398 | Rated ESS power | U32, gain 1000, kW | **216** on SPC161 (2 × 108, the cabinets' rated power 30238); **280.8** on SPC275 (2 × Pmax). The base for 40383 |
| 40412 / 40697 | Min / max active power adjustment | I32, gain 10, kW | −225.1 / 335.8: −40490, and 40492 + 55 kW of PV |
| 40490 / 40492 | Max ESS charge / discharge power now | U32, gain 1000, kW | ≈ 225.2 (varies) / 280.8 (2 × Pmax) |
| 40392 | Active ESS power | I32, gain 1000, kW | AC side: negative = charge, positive = discharge (measured 2026-09-28 and 2026-11-03) |
| 40507 | ESS charge/discharge power | I32, gain 1000, kW | battery side: positive = charge, negative = discharge (measured 2026-09-28 and 2026-11-03) |
| 30014 | ESS active power (fast) | I32, gain 1000, kW | fast interface; same sign as 40392 (measured 2026-09-28 and 2026-11-24) |
| 40468 / 40470 | Energy charged / discharged today | U32, gain 100, kWh | = sum of the cabinets' daily counters |
| 40488 / 40489 / 40207 | Number of ESSs / PCSs / running PCSs | U16 | **0** / 2 / 2. 40488 does not count network-attached ESSs; use 40489 |
| 40217 / 40218 | End-of-discharge / end-of-charge SOC (RO) | U16, gain 10 | 5.0 / 100.0 |

### Power meter (unit 3)

SL §2.4 states positive = fed to the grid. **On this site it is the opposite:
positive = import, negative = export** (measured 2026-11-03, see below). Key
registers: 32278 active power (I32, gain 1000, kW), 32335/32337/32339 per-phase
active power, 32357 / 32349 positive / negative active energy (I64, gain 100;
which one is import follows the meter direction setting, so check it against
32278 before use). If gok
takes over dispatch, the feed-in cap and self-consumption depend on this meter
(see below).

### Timing

SL §4.3.1 and §4.2.4: control cycle ≥ 200 ms, query cycle ≥ 100 ms, suggested
polling of ESS data every 2 s, response timeout 5 s. gok's 10 s poll is well
inside that.

### Errata in the logger document

These matter if the table is ever machine-extracted like the cabinet one:

- Row 43 repeats 40384. Row 52 repeats 40402, where the change history shows
  it should be 40404.
- 40446 appears twice (rows 71 and 91). The I64 registers 40446/40450/40454/40458
  are listed with quantity 2. An I64 needs 4.
- The DST state enum (40007) lists `1` twice.
- The ESS rows in SL §3.7, §3.8 and §3.10 carry the PV text "the independent PV
  adjustment port supports only arrays with AC coupling". It evidently applies to
  the ESS ports as well.
- Gains are not uniform across related registers: 40420 and 40381 use gain 10,
  while 40430 uses 1000. Encode each one from its own row.

## Logger and meter validated, 2026-09-28 (stage 2b)

Read from the laptop over VPN (`10.0.80.154`), midday, both cabinets charging
from PV at 10–14 kW. `identify`, `dump -all` and `alarms` at unit 0, `identify` and `dump` on
the meter at unit 3, then `watch -device logger` for 24 minutes (110 samples).

**Address space, word order and gain at unit 0 are confirmed: 40484 = 430.08 kWh.**
All 78 logger registers (`dump -all`) and all 22 meter registers read; no alarms raised (50000–50007 all 0),
40578 = 0 (no 40430 override), 42454 = 0 (PPC comms normal).

| Register | Read | Meaning |
|---|---|---|
| 40737 / 41889 | 6 / 6 | Export Limitation, as in the UI. 41889 reads the same value as 40737 (half of open question 2) |
| 40398 | 216 kW | 2 × 108 kW rated, **not** 2 × 140.4. It is the reference for 40383 |
| 40738 / 40802 | 55 kW / 1–8 % | Not an ESS dispatch readback in this mode: 55 kW is 40396 rated PV power, and 40697 = 280.8 + 55 |
| 40381 40383 40420 40428 40378 40380 40430 | `0x7FFFFFFF` / `0x7FFF` / `0xFFFFFFFF` / `0xFFFF` | **Never written: the type's maximum is the "not set" sentinel.** A driver must decode it as *unset*, not as a huge setpoint. `Register.Unset` detects it and `essprobe` shows it as "not set" |
| 42470 / 42471 | **0 / 0** | Not the 100 / 5 the UI shows (40218 / 40217 do read 100 / 5). The RW array SOC parameters are not populated while the battery works in *Maximum self-consumption* |
| 41947 / 41948 / 41949 | 0 / 300 s / 1 | Array shutdown on comm timeout is off |
| 40488 | 0 | Number of ESSs: does not count network-attached cabinets |
| 30068 / 40476 | 10560.93 / 10560.93 kWh | *Total energy fed to grid* equals *total energy discharged* to the hundredth. The logger evidently books all ESS discharge as grid feed-in; do not use 30068 as an export counter |

### Polarity of the plant-level power registers (open question 4)

While charging (SOC 77.5 → 78.5 %, *energy charged today* +4.96 kWh, *energy
discharged today* flat at 0.11 kWh):

| Register | Read | Convention |
|---|---|---|
| 40392 Active ESS power | −11 … −14 kW | AC side: **negative = charge** |
| 30014 ESS active power (fast) | −11 … −14 kW | AC side: **negative = charge**; tracks 40392 within ~0.3 kW |
| 40507 ESS charge/discharge power | +11 … +14 kW | battery side: **positive = charge**, the mirror of 40392 |

The same split as the cabinets' 32986 and 30417. `watch` agreed on every SOC
step. The discharge direction was not observed in this session. 40392 and 40507
were confirmed while discharging on 2026-11-03, 30014 on 2026-11-24 (below).

Discharge, 2026-11-24, read from the Pi on the site LAN while an EV charged on
PE00005 (SOC 92 %):

| Register | Read | Convention |
|---|---|---|
| 30014 ESS active power (fast) | +25.1 … +25.9 kW | **positive = discharge**; tracks 40392 within ~0.3 kW and moved one sample earlier |
| 40392 Active ESS power | +25.1 … +25.6 kW | positive = discharge |
| 40507 ESS charge/discharge power | −25.1 … −25.6 kW | negative = discharge |

The meter (32278) stayed near 0 kW, so PE00005 is behind the logger's meter.

### Meter at unit 3

Voltages 237–240 V phase, 412–416 V line. 32278 hovered around 0 (±0.3 kW),
consistent with the logger's export-limitation loop holding grid exchange at zero.
32341 total = 32357 positive (1077 kWh) − 32349 negative (8627 kWh). This section
first read 32349 as lifetime import. **That was wrong:** 32349 is export and 32357
is import, measured 2026-11-03. It was inferred from magnitudes, not yet
checked against a direction of flow.

### Connectivity

One outage in 24 minutes: from 11:39:43Z every request failed with a TCP **dial**
timeout for about 6 minutes, then the probe reconnected by itself. Ping was
fine afterwards. Whether that was the VPN or the logger dropping its client is
unknown. It belongs to open question 6, and it is one more reason for stage 4 and
production to run from a Pi on the site LAN.

### Consequence for stage 3

The planned proof, writing 42470's current value back, would write **0**. That is
outside [90, 100], so it is no longer a no-op. Candidate replacement: **41948**
(comm exception detection time, RW U16, [60, 1800], currently 300). Writing 300
back changes nothing and exercises both `0x06` and `0x10`. That register is also
unrelated to dispatch. It does belong to a protection feature (41947) that is off.

## Read-back, 2026-11-03

Read from the laptop over VPN at 10:17Z, no alarms raised, active power control
mode still 6. The Huawei team has updated the logger firmware since 2026-09-28.

| Item | 2026-09-28 | 2026-11-03 |
|---|---|---|
| Logger firmware | V300R024C10SPC161 | **V300R024C10SPC275** |
| 40398 Rated ESS power | 216 kW | **280.8 kW**. The reference for 40383 moved with it |
| 42470 / 42471 Array SOC limits | 0 / 0 | **100 / 5**, now matching the UI |
| 40738 Scheduling target | 55 kW | 50 kW |

The SmartLogger document still describes SPC161's issue; recheck any write-path
assumption against the running firmware before stage 4.

The read-only driver returned plausible readings from the real site. PV, ESS and
meter are read in separate requests, so while power is moving the derived
consumption can be off for a sample. Use averages rather than single samples.

**Meter direction, measured.** Over 30 minutes the logger's *Grid import today* (40513)
rose 0.04 kWh with export (40511) flat, and meter 32357 rose by the same 0.04 kWh with
32349 flat. So 32357 is import and 32349 export. FusionSolar agrees: about 3 kWh a day
imported and 83 exported in October, against 3 and 82 from the deltas below. Power follows
the counters: over 176 samples, `PV + ESS + 32278` stays near the site's load (minimum
−1.8 kW), while `PV + ESS − 32278` reaches −16.9 kW. The driver and `essprobe` read the
meter this way.

Counter deltas since 2026-09-28, 35.9 days:

| Counter | Delta | Per day |
|---|---|---|
| 32357 Meter positive (import) | 110 kWh | 3 kWh |
| 32349 Meter negative (export) | 2,945 kWh | 82 kWh |
| 40476 ESS discharged | 3,621 kWh | 101 kWh |

## Handing over control

What the document settles:

- **Dispatch goes to the logger, not to the cabinets.** gok writes 40381 once at
  unit 0 and the logger splits it across both PCSs, still enforcing its own
  SOC limits. The cabinet registers 42913/42915 would be overwritten anyway.
- **The communication-loss fallback lives at the logger.** It uses the
  "Communication abnormality detection time" (3.0 s) and the "PCS power limit upon
  communication failure" (0 %). A dispatch through the logger therefore has a watchdog,
  which a cabinet write lacks. **Not yet established:** whether the timer counts
  any Modbus request or only dispatch writes, and whether it applies outside
  remote communication scheduling.
- **The battery working mode cannot be switched over Modbus.** Any handover
  starts with a manual UI change on site or over VPN. Confirmed by test: neither
  41889 = 6 (incident 2026-12-18) nor 42256 = 2 (T4, 2026-12-19) brings the
  plant back to self-consumption after a 40381 write.

The site can go one of three ways:

| | A. Full remote dispatch | B. Switch only for gok windows | C. Coexist, no writes |
|---|---|---|---|
| Logger UI (once) | Battery: *grid dispatch*; active power: *remote communication scheduling* | Battery stays *max self-consumption* | Battery: *TOU* or unchanged |
| gok writes | 40381 continuously | 41889 → 4 plus 40381 inside windows; 41889 → 6 afterwards | nothing |
| Self-consumption / 99 kW cap | **gok must re-implement both** from meter 32278 | logger's own, outside windows | logger's own |
| Fits gok's manual/auto model | "auto" does not exist | yes: manual = 4, auto = 6 | n/a |
| Unknown | keepalive semantics | **whether the logger honours 40381 while the battery is in self-consumption mode**, and the 41889 enum | price-driven changes stay manual |

**Recommendation: aim for B and verify it before choosing.** It maps directly
onto `SwitchOperatingModeToManual/Auto` and keeps the logger's proven
self-consumption loop outside gok's windows. The site's EV discharge already
works under that loop. B rests on one fact that only Huawei or a test can supply:
whether 40381 takes effect while the battery is still in *Maximum
self-consumption*. If it does not, choose between A (gok becomes the plant
controller) and C (static TOU in the UI) on business grounds.

**Outcome:** 40381 does act from self-consumption (T2), but B fails on the way
back: after the first 40381 write the logger leaves self-consumption (41889 /
40737 → 4, 42256 → 6) and no Modbus write returns it (41889 = 6: incident
2026-12-18; 42256 = 2: T4). Only the web UI does. So B is not feasible; the
owner chose C.

### Decision 2026-12-19: TOU, no writes from gok

Owner decision (P-257): Electrolinera_Pedernoso stays on the logger's
**TOU** battery working mode with **end-of-charge SOC 90 %**, configured in the
web UI. gok does not write to the logger; the `huawei` driver stays read-only.

Rejected: permanent control from gok (option A: remote communication
scheduling, gok computes the setpoint every second, self-consumption included).
If gok or the Pi fails, the ESS stands at 0 kW until someone changes the mode
in the web UI.

`essprobe` (including `scan`) and `dispatchtest` remain as diagnostic tools.
`dispatchtest` writes must not be run on this site except for diagnostics, with
the owner at the web UI ready to roll back.

Whichever way it goes, while the logger is in remote communication scheduling
its Export Limitation loop is off, so the **99 kW feed-in cap** falls to gok. With
50 kW of PV nameplate, any discharge setpoint ≤ 49 kW keeps export ≤ 99 kW
regardless of load. Above that, limit dynamically from meter 32278. Charging from
the grid has the mirror-image concern: check the contracted import power
(*potencia contratada*) before any charge setpoint above what the connection allows
alongside the EV chargers.

## Network notes

- **The logger is the only path.** `10.0.80.129/.130` answer nothing on the LAN;
  the cabinets sit on the logger's downstream segment and are addressed by
  Modbus unit ID behind it.
- **The Modbus TCP link is whitelisted.** *Enable (Limited)* admits only
  `10.0.80.155` and `10.0.80.154`. A Pi on site needs its address added, or it
  will be refused. SL table 4-4 defines exception `0x80 NO PERMISSION` for
  this kind of failure.
- **Port 27250 is not Modbus.** It is the port the SmartLogger dials out on to
  reach FusionSolar; the NAT rule reaches a closed port. (§4.2.1.4 of the
  cabinet document describes a reverse mode where the device dials out to a
  master; not needed while the VPN works.)
- **Do not forward 502 to the internet.** Modbus has no authentication of any
  kind and the VPN already works.

## Verifying the connection

`essprobe` reads three point tables, selected with `-device`: `ess` for a
cabinet (the default), `logger` for the SmartLogger at unit 0, and `meter` for
the power meter at its unit ID (3 here). Flags may go before or after the
command.

```bash
go build -o essprobe ./cmd/essprobe
./essprobe -addr 10.0.80.91:502 -unit 0 -device logger identify
```

At unit 0, `identify` returns the device list and the logger nameplate check.
The device list comes from the `0x2B`/`0x0E` code-3 query (§4.3.6.2, SL §4.3.7.2)
and gives each downstream device's model, software version, ESN and device ID. The
decisive value in the nameplate check is **40484 = 430.08 kWh**, the sum of the
cabinets' RatedCapacity. It confirms address space, word order and gain for unit 0
in the same way RatedCapacity does for a cabinet. The check also shows the active
power control mode (40737, expected 6), 41889 next to it, what the logger is
dispatching now (40738), and the array SOC limits.

The ESS unit IDs are **5 and 6**, and only in logical-address mode; they come
from **Mantenimiento → Gestión de dispositivos** in the logger UI. The `Net.8.129`
/ `Net.8.130` names in FusionSolar are not unit IDs.

Per ESS unit:

```bash
./essprobe -addr 10.0.80.91:502 -unit <id> identify   # RatedCapacity must read 215
./essprobe -addr 10.0.80.91:502 -unit <id> dump
./essprobe -addr 10.0.80.91:502 -unit <id> watch -interval 10s -out ess-<id>.jsonl
```

**`RatedCapacity` (30236) is the single check that validates everything.** It is
a U32 with a gain of 1000. On a LUNA2000-215, a reading of `215.0` confirms the
address space, the word order and the gain at once. If it reads 216, or millions,
the mapping is wrong and nothing else read from the device means anything.

The logger and the meter (stage 2b):

```bash
./essprobe -addr 10.0.80.91:502 -unit 0  -device logger dump -all
./essprobe -addr 10.0.80.91:502 -unit 0  -device logger alarms
./essprobe -addr 10.0.80.91:502 -unit 0  -device logger watch -interval 10s -out logger.jsonl
./essprobe -addr 10.0.80.91:502 -unit 3 -device meter identify   # voltages ≈ 230 / 400 V
./essprobe -addr 10.0.80.91:502 -unit 3 -device meter dump
./essprobe -addr 10.0.80.91:502 -unit 0 -device logger scan -from 40000 -to 49999 -out scan.tsv   # raw range, no point table
```

`watch -device logger` correlates the sign of 40507, 40392 and 30014 with the
direction the plant SOC (40515) moves, and prints a verdict for each one on exit.
Run it while the battery is cycling, as was done for the cabinets. That settles
open question 4 without writing anything. Any change to 40381, 40383, 41889 or the
other logger setpoints is reported as "ANOTHER MASTER WROTE".

If the logger refuses a batched read with `0x02` (a gap between documented
registers), `essprobe` re-reads that block one register at a time. The dump then
shows exactly which address is unsupported, instead of failing the whole block.

## What is built

| Path | Contents |
|---|---|
| `internal/modbus/` | Modbus-TCP client (`0x03`, `0x2B`/`0x0E`) and a separate `Writer` (`0x06`, `0x10`) |
| `internal/modbus/modbussim/` | in-process server for tests and offline work; accepts writes |
| `battery/driver/huawei/registers.go` | all 168 signals of the cabinet table 3-1, enums, pack helpers |
| `battery/driver/huawei/codec.go` | words ↔ values: gain, sign extension (up to I64), range checks |
| `battery/driver/huawei/alarms.go` | all 207 alarms of the cabinet table 3-2, plus decoding |
| `battery/driver/huawei/smartlogger.go` | 70 logger registers of SL table 2-1 (dispatch, mode, protection, plant telemetry) and 22 meter registers of SL table 2-5 |
| `battery/driver/huawei/smartlogger_alarms.go` | all 90 alarms of SL table 2-2, with sub-IDs, causes and severity |
| `battery/driver/huawei/alarm_reader.go` | reads the active alarms of the logger and every cabinet for the telemetry (P-192) |
| `battery/driver/huawei/blocks.go` | batching reads into `0x03` requests |
| `battery/driver/huawei/devicelist.go` | parsing the vendor device-description format |
| `battery/driver/huawei/driver.go` | read-only `driver.Driver` for the whole array at unit 0, with the grid meter and alarms |
| `cmd/essprobe/` | read-only field diagnostic for cabinet, logger and meter; `scan` reads raw ranges outside the point tables |
| `cmd/writeproof/` | stage 3: writes an allowlisted unit-0 register's current value back with `0x06` and `0x10` |

The SmartLogger tables were checked mechanically against the PDF. Every
register's address, type, access and gain, and every alarm's ID, sub-ID, word and
bit, match the extracted rows. The logger table covers the rows relevant to ESS
dispatch and plant telemetry. It leaves out PV-only statistics, black start, IV
scanning, Japanese remote-output signals and the write-only commands. The two
alarm bits the document assigns twice (50005 bits 13 and 14) are kept with both
claimants, so a raised bit reports both.

### The read-only driver

Alarms (P-192): every minute the driver reads the logger's alarm words and
those of every LUNA2000B cabinet the logger's device list names (re-read
hourly), and sends the active ones with the telemetry. The control server
records their start and end, mails the serious ones and shows them in the UI;
see `doc/service-api.md`, section *Vendor alarms*. Severity comes from SL
table 2-2; table 3-2 has none, so cabinet alarms carry no level.

`driver: huawei` with `url: modbus://<logger>:502` (add `?meter_unit=N` if the meter
is not at unit 3; no token is needed). One gok battery is the ESS array behind one
SmartLogger. Enable it with no schedules and no charger link.

| `entity.SystemStatus` | Source |
|---|---|
| `USOC`, `RSOC` | 40515. Outside 0–100 % the reading is refused |
| `RemainingCapacityWh` | 40482 |
| `PacTotalW` | 40392, AC side, negative = charge. The discharge direction is still inferred |
| `ProductionW` | 40388 |
| `GridFeedInW` | meter 32278 with the sign reversed: on this site 32278 is positive on import |
| `ConsumptionW` | `ProductionW + PacTotalW − GridFeedInW`, floored at 0. The EV chargers are behind the meter: sessions give 94–100 % of FusionSolar's consumption in August and October |
| `BatteryCharging`, `BatteryDischarging` | `PacTotalW` beyond ±100 W |
| `OperatingMode` | always `2` (auto): the logger runs the array |

A failure on either unit fails the whole reading, as does a register holding the
maximum of its type. The driver never constructs a `modbus.Writer`. `StartDischarge`,
`StartCharge` and `SwitchOperatingModeToManual` return `ErrReadOnly`; `StopDischarge`,
`StopCharge` and `SwitchOperatingModeToAuto` succeed without touching anything, since
there is nothing to undo. The connection closes after 30 s without a poll, which
releases the logger's client slot when a worker restarts.

Solar and grid power travel in telemetry as `production_w` and `grid_feed_in_w`, and
are stored per minute in `telemetry_history`: `production_avg_w`, `grid_avg_w`,
`grid_max_w` and `grid_min_w`, the strongest import of the minute.

### The read-only guarantee

`modbus.Client` has no write method. Writes (`0x06`, `0x10`) live on
`modbus.Writer`, which exists only through an explicit `modbus.NewWriter(client)`.
The guarantee is therefore **no call sites**, not "no code": a binary that
never calls `NewWriter` cannot alter equipment state. `essprobe` does not call
it, which is what keeps it safe to run against a site in production service.
The only callers today are `cmd/writeproof` and `cmd/dispatchtest`; check with
`grep -rn 'modbus.NewWriter' --include='*.go' .` before trusting a binary as
read-only. 40381 is an I32, so dispatch needs `0x10`. `0x06` alone cannot write it.

`Writer` never retries. If the transport fails after a write was sent, the
device may or may not have applied it, and only a read-back can tell.

### How the tables were generated

Not transcribed by hand (`huawei/regen_tables.py`). `pdftotext -layout` on the PDF, then parsed by column
offsets taken from each page's own header row, then the Go literals emitted from
the parsed JSON. The parse self-validates: 168 rows with sequential numbering,
every type/access/gain in a legal set, no duplicate addresses, alarms confined to
the 52 documented alarm words. Every emitted literal was diffed back against
the source rows. Worth redoing the same way if Huawei issues a revision.

Two parsing traps, in case it is repeated: full-width CJK glyphs (`（`) bleed one
character left into the previous column, and rows wrap such that a row number
like 154 arrives as `15` then `4` on consecutive lines.

The SmartLogger tables were written by hand as a subset rather than
generated, because the errata (above) break the "no duplicate addresses" and "type
matches quantity" checks. They were then diffed against rows extracted with
`pdftotext -layout`, which found no mismatches. Regenerating the whole of SL table
2-1 would need explicit overrides for those errata, not loosened checks.

## Cabinet register map essentials (units 5, 6)

Addresses are **literal Modbus PDU addresses**. The document's own example
(§4.3.3.4) reads 32306 as `0x7E32`, so there is no 40001-style offset. Only
function codes `0x03`, `0x06`, `0x10` are supported (§4.3.1); everything is in
the holding-register space. Port 502 (§4.2.1.4).

Cabinet control surface. These registers are **no longer the planned write
path**, since the logger overwrites them and they have no watchdog:

| Register | Signal | Notes |
|---|---|---|
| 42000 | Power on/off | 1 = run, 2 = off (not 0/1) |
| 42915 | Active power (kW) | I32, gain 1000 → wire carries watts |
| 42913 | Active power (%) | I16, gain 100, [-100, 100]. The logger writes this one |
| 42936 | Active power baseline | reference for the % form |
| 42002 | Charge cut-off SOC | **[90, 100]**, much narrower than our `soc_limit` |
| 42003 | Discharge cut-off SOC | **[0, 15]** |
| 42207 | Charging confirmation | write-only |
| 43133 | Working mode | 0 = PQ, 1 = VSG. **Not** a Sonnen auto/manual equivalent |

`42915`'s range is `[RPmax, Pmax]`, which is dynamic, so it has to be read at
runtime from 33097 and 32853, both of which are in the table.
`Register.Encode` therefore leaves it unbounded, while enforcing the four registers whose bounds are literal.

The cabinets stay the source of per-rack detail: temperatures, rack current,
alarms (table 3-2), and working status.

## Open questions

1. **Does 40381 act while the battery working mode is *Maximum
   self-consumption*?** This decides between options B and A/C. Ask Huawei or the
   installer first. Otherwise test it in stage 4. **Yes** (T2, 2026-12-18):
   the logger took 40381 = +10 kW from self-consumption and executed it for the
   full 120 s, switching itself to mode 4 to do so (see 2).
2. **The 41889 enum.** It reads 6 next to 40737 = 6 (2026-09-28), so the values
   look shared. Does writing 4 / 6 switch the mode the way the UI does? **No**
   (2026-12-18). T2 (+10 kW): the first write of 40381 switched 41889 and 40737
   from 6 to 4 by itself, `dispatchtest` had not written 41889. At the end, in
   mode 4, the logger answered `0x04` (slave node failure) to both
   `0x7FFFFFFF` and 0 kW on 40381; 40381 read 10 kW, about 20 s later 0, ESS
   0 kW, and the plant stayed in mode 4 until the owner set Active Power Control
   → Export Limitation and Battery → Maximum self-consumption in the web UI.
   Then 41889 = 40737 = 6 and 40381 read unset again on its own. The −10 kW run
   (`dispatchtest` a741be8) again moved 41889 to 4 on the first 40381 write
   (40737 stayed 6). At the end `dispatchtest` wrote 41889 = 6; 41889 and 40737
   read 6 and 40381 unset again on its own, yet from 22:29:16Z, 1–5 s after
   that write, the ESS discharged about 73 kW with about 95 kW export (1 s peak
   128 kW, above the 99 kW limit) for about 2 min, until the owner reselected
   Battery → Maximum self-consumption in the web UI; see
   [the incident](#incident-2026-12-18). So writing 41889 does not restore the
   battery working mode, and the register the UI changes for *Maximum
   self-consumption* is not known. `dispatchtest` no longer writes 41889 at the
   end of a run. 2026-12-19: `essprobe dump -all` before and after a UI mode
   switch differs in no documented register, so the register is outside the
   point tables. `essprobe scan` of unit 0 then found **42256**: 2 in
   *Maximum self-consumption*, 5 in *TOU*; see
   [the search](#battery-working-mode-register-search). **42256 is not a
   rollback either** ([T4](#t4-42256-as-the-rollback-2026-12-19), 2026-12-19):
   the first 40381 write moved it from 2 to 6; writing 2 at the end was
   accepted but it read back 6 and stayed 6 until the web UI rollback. There is
   no known Modbus path back to self-consumption. Closed by the
   [decision](#decision-2026-12-19-tou-no-writes-from-gok): no writes from gok.
3. **Keepalive semantics of the 3.0 s timer.** Does it count any request, or only
   dispatch writes? gok's controller sends a setpoint only when it changes, so a
   driver on this path needs its own refresh loop (≤ 1 s) either way. The
   fallback must also be seen to work (stop writing → ESS power to 0 within about
   3 s) before any unattended use. **Partly answered**
   (2026-12-18): in mode 4 the ESS goes to 0 once the writes stop (T2, about
   20 s), but it does not return to self-consumption; that takes the UI.
   The 3.0 s figure and what counts as keepalive are still open; with no writes
   from gok ([decision](#decision-2026-12-19-tou-no-writes-from-gok)) they no
   longer block anything.
4. **Sign of 40381.** Inferred as negative = charge; settled only by the first
   write. **Confirmed both ways** (2026-12-18): plus = discharge (T2, +10 kW),
   minus = charge (−10 kW, charging 9.97 kW). The
   read-only registers are settled while charging (2026-09-28): 40392 and
   30014 negative = charge, 40507 positive = charge. Discharge confirmed: 40392
   and 40507 on 2026-11-03, 30014 on 2026-11-24.
5. **Grid limits** if dispatch is taken over: the 99 kW feed-in cap (a static
   ≤ 49 kW discharge cap covers it) and the contracted import power for grid
   charging.
6. **Concurrent client limit** on the logger, and whether Modbus TCP traffic
   affects the FusionSolar link. The logger document is silent on both. Also the
   ~6 min loss of TCP connectivity during the 2026-09-28 watch: VPN or logger?

## Bring-up stages

| Stage | Where it runs | Risk |
|---|---|---|
| 0: build probe and simulator | local | none. **Done** |
| 1: identify, nameplate check, dump (cabinets) | laptop over VPN | one client slot. **Done** |
| 2: observe cabinets: polarity, competing master, alarm baseline | Pi on site preferred | one client slot. **Polarity and dispatcher done**; multi-day baseline pending |
| 2b: logger and meter: `identify`, `dump -all`, `alarms`, then `watch -device logger` while cycling | laptop over VPN | read-only. **Done 2026-09-28**; discharge polarity pending |
| 3: write-path proof at unit 0: read 41948 and write the same value back, once with `0x06` and once with `0x10` | laptop over VPN | no behavioural change. **Done 2026-09-28**: `0x06` and `0x10` accepted, 41948 unchanged at 300 s |
| 4: logger handover (UI change) and first 40381 setpoint, **including the communication-loss test** | Pi on site | needs owner sign-off and a check of the grid limits. **Closed 2026-12-19**: 40381 works both ways (T2), but no Modbus write returns the plant to self-consumption (incident 2026-12-18, T4); [decision](#decision-2026-12-19-tou-no-writes-from-gok): TOU in the UI, no writes from gok |

Stage 2b's single decisive check is **40484 = 430.08 kWh**, the unit-0
counterpart of the cabinets' RatedCapacity check. It passed; see
[the stage 2b results](#logger-and-meter-validated-2026-09-28-stage-2b).

Stage 3 writes a register's own current value. That proves the function code and
write permission (no `0x80`/`0x01` exception) while changing nothing. 42470 was
the first choice but reads 0, outside its own range, so the target is now 41948
(currently 300 s, range [60, 1800], not a dispatch input).

```bash
go build -o writeproof ./cmd/writeproof
./writeproof -addr 10.0.80.91:502          # dry run: reads, checks, prints the plan
./writeproof -addr 10.0.80.91:502 -yes     # 0x06, read back, 0x10, read back
```

`writeproof` accepts only allowlisted registers (41948 today), always at unit 0.
It refuses a current value that is unset or outside the documented range, and it
writes back exactly the words it read. After each write it reads the register
again, stopping at the first mismatch and printing the value to restore. A `0x80`
exception means this host is not on the logger's Modbus TCP whitelist.

Run on 2026-09-28 from `10.0.80.154`:

```
read Comm exception detection time@41948 = 300 s (words [012C])
0x06 accepted, read back 300 s: unchanged
0x10 accepted, read back 300 s: unchanged
write path proven: value unchanged
```

So the logger accepts writes at unit 0 with both function codes from a
whitelisted host, and 40381 (an I32, `0x10` only) is reachable once stage 4
is approved.

Stage 4 no longer strictly requires a host on the site LAN, because the logger's
comm-loss limit unwinds a stranded setpoint. That holds only after the fallback
has been seen to work in the same session: stop writing and watch 30014/40392 go
to 0. Until then, and for production in any case, run it from a Pi on the site
LAN (added to the Modbus TCP whitelist) so that a multi-day recording and a live
setpoint do not depend on a VPN session. Start with a small discharge
(≤ 10 kW), in a window with no EV sessions.

`dispatchtest` runs the stage 4 tests. It writes only 40381, 41889 and 42256,
at unit 0, through an allowlist; 41889 only when `-method` is given, once, at
the start, never at the end; 42256 only with `-final-battery-mode 2`, once, at
the end (below). It
caps the setpoint at ±20 kW, rewrites it every second and stops on its own
after `-duration` (120 s by default, 30 min at most), on Ctrl-C/SIGTERM or on an
error. Every second it logs 40381, 40738, 40392, 30014, 40515, meter 32278,
41889, 40737 and 42256 to a CSV. Without `-yes` it reads and prints the plan; with
neither `-power` nor `-method` it only logs. `-yes` is refused without
`-i-know-rollback-is-ui-only`.

**The rollback is in the web UI only.** The logger moves 41889 (and sometimes
40737) to 4 by itself on the first 40381 write, and writing 41889 back does not
restore the battery working mode (open question 2). The end of every run that
wrote anything:

1. the setpoint is no longer written; with `-final-battery-mode 2`, 42256 = 2
   is written and read back (below);
2. 40381 is read; only if it was written and does not hold its value from before
   the run (`0x7FFFFFFF`, "unset") is that written back, and if that fails, 0 kW.
   In mode 4 the logger refused both in T2; the failure is reported;
3. a block is printed: *Roll back in the web UI now: Active Power Control →
   Export Limitation, Battery → Maximum self-consumption; then check
   41889/40737 = 6, 40381 unset, ESS not discharging to grid*;
4. reading goes on into the same CSV for `-tail` (30 s by default, phase
   `after`), with a `WARNING` line for every second in which 30014 > +20 kW
   (ESS discharging) or 32278 < −20 kW (export). A second Ctrl-C ends it;
5. 41889, 40737 and 42256 are read once more and the block is printed again.
   The exit status is non-zero if 41889 then differs from its value before the
   run, if 42256 does not read the value written, or if any step failed.

So the operator rolls back in the UI while the tail runs, and the tail shows
whether the plant came back.

```bash
go build -o dispatchtest ./cmd/dispatchtest
./dispatchtest -addr 10.0.80.91:502                                   # log only
./dispatchtest -addr 10.0.80.91:502 -power 10                         # dry run: reads, prints the plan
./dispatchtest -addr 10.0.80.91:502 -power 10 -tail 3m -yes -i-know-rollback-is-ui-only   # +10 kW for 120 s, then roll back in the UI
./dispatchtest -addr 10.0.80.91:502 -power 10 -stop-writes-after 60s -tail 3m -yes -i-know-rollback-is-ui-only   # Q3
```

With `-final-battery-mode 2` it also writes **42256 = 2** (Maximum
self-consumption) once at the end, right after the setpoint stops and before
the 40381 restore, and reads it back. It writes even if 42256 already reads 2:
whether the write has the UI's effect is what is tested (the UI rollback of
2026-12-18 was a reselection of the mode already shown). A failed 42256 write
is reported and the 40381 restore still runs. The run is refused unless 42256
reads 2 before it starts, the final read includes 42256 and the exit status is
non-zero if it does not read 2 then. 42256 is logged every second in every run
(last CSV column). The rollback block then says the 42256 write is under test
and the web UI rollback must stay ready. 41889 is still never written at the
end. T4 showed the 42256 write has no effect (below), so the option remains only
as a diagnostic.

#### T4: 42256 as the rollback, 2026-12-19

`dispatchtest` 64e14d8, run from the Pi `elpedernoso`, no charging sessions,
owner at the web UI. Before: 41889 = 40737 = 6, 40381 unset, 42256 = 2.

```bash
./dispatchtest -addr 10.0.80.91:502 -power -10 -duration 120s -final-battery-mode 2 -tail 3m -log t4-42256.csv -yes -i-know-rollback-is-ui-only
```

| Time / phase | What happened |
|---|---|
| 21:43Z, first 40381 write | 41889 and 40737: 6 → 4; **42256: 2 → 6** (undocumented value, apparently remote/dispatch control) |
| 120 s at −10 kW | executed: 30014 ≈ −10 kW, grid 32278 ≈ +14.5 kW import |
| end: 42256 = 2 | accepted, no Modbus exception, but **read back 6 at once and stayed 6**: the write has no effect |
| end: 40381 restore | `0x7FFFFFFF` refused with `0x04` (as in T2); the fallback wrote 0 kW |
| 3 min tail | ESS 0 … −0.4 kW, grid +1 … +2 kW; no discharge, no export, no WARNING |
| owner rollback in the web UI | Active Power Control → Export Limitation, Battery → Maximum self-consumption |
| 21:48Z read | 41889 = 40737 = 6, 42256 = 2, 40381 unset, **40738 = 0 kW** (it had been stuck at −10 kW since 2026-12-18), ESS ≈ +1 kW, grid ≈ 0 |

**Result:** writing 42256 is not a rollback. Together with the incident of
2026-12-18 (41889 = 6), there is no Modbus write that returns the plant to
self-consumption; only the web UI does. This rules out option B and led to the
[decision](#decision-2026-12-19-tou-no-writes-from-gok).

### Incident 2026-12-18

−10 kW run with `dispatchtest` a741be8 (`-power -10 -yes`; before: 41889 =
40737 = 6, 40381 unset, battery in *Maximum self-consumption* set in the UI).
The setpoint ran as asked (charging 9.97 kW). At the end `dispatchtest` wrote
41889 = 6 and read back 41889 = 40737 = 6, 40381 unset. From 22:29:16Z, 1–5 s
after that write, the ESS discharged about 73 kW and the site exported about
95 kW (1 s peak 128 kW, above the 99 kW export limit), while 40738 kept
reading −10 kW. It lasted about 2 min, until the owner reselected Battery →
Maximum self-consumption in the web UI (Export Limitation was already on);
then ESS about 1 kW, grid about 0. Logs on the Pi: `t2-plus10.csv`,
`t2-after.csv`, `t2-minus10.csv`. Since then `dispatchtest` never writes 41889
at the end of a run (P-257).

Next step: find the battery working-mode register, see
[the search](#battery-working-mode-register-search): found, 42256; writing it
is tested in [T4](#t4-42256-as-the-rollback-2026-12-19).

### Battery working-mode register search

2026-12-19: `essprobe dump -all` on unit 0 (logger) and units 5, 6 (cabinets),
taken before and after switching Battery → *Maximum self-consumption* ↔ *TOU*
in the web UI, differ in no documented RW register. The register the UI
changes is outside the point tables (P-257).

`essprobe scan` reads a raw range with `0x03` only, without a point
table. A block the device refuses is split (halves down to 8, then single
registers), so readable registers next to refused ones are kept; refused
addresses go into the header as ranges with the exception. One line per
readable register, `addr<TAB>raw-hex<TAB>uint16<TAB>int16`, in address order;
header lines start with `#`. Flags: `-from` (40000), `-to` (49999, inclusive),
`-block` (64, max 125), `-pause` (50ms between requests, the agent reads the
same logger), `-out` (file, else stdout), `-skip-known-measurements` (leaves
out the RO registers of the `-device` table; still read), plus the usual
`-timeout`/`-retries`. Three requests in a row without an answer stop the
scan; what was read is written with `# INCOMPLETE`.

Procedure, per unit (0 with `-device logger`, then 5 and 6), nothing else
changed in between:

```bash
S="./essprobe -addr 10.0.80.91:502 -unit 0 -device logger scan -from 40000 -to 49999 -skip-known-measurements"
$S -out base1.tsv; $S -out base2.tsv          # two scans, mode unchanged: what moves by itself
# switch Battery → TOU in the web UI
$S -out after.tsv
# switch back to Maximum self-consumption in the web UI
$S -out back.tsv
diff <(grep -v '^#' base1.tsv) <(grep -v '^#' base2.tsv) | awk '/^[<>]/{print $2}' | sort -u > noisy
diff <(grep -v '^#' base2.tsv) <(grep -v '^#' after.tsv) | awk 'NR==FNR{n[$1];next} /^[<>]/ && !($2 in n)' noisy -
```

A candidate changes in `after` and returns in `back`. If 40000–49999 shows
nothing, widen the range (30000–39999 next, then the rest of 0–65535).

**Result, unit 0, 40000–49999, 2026-12-19** (owner switching in the web UI):

| Scan | Battery mode in the UI | 42256 |
|---|---|---|
| `base1` | Maximum self-consumption | 2 |
| `base2` | Maximum self-consumption | 2 |
| `after` (`tou`) | TOU | **5** |
| `back` | Maximum self-consumption | **2** |

42256 is the only register that changed with the mode and came back. It is the
*Working mode* register deleted from the logger document in issue 45, and the
values match Huawei's storage working-mode enum (2 maximise self-consumption,
5 TOU LUNA2000). 40390, 40584, 40590 and 40596 changed once and did not change
back: counters or flags, not the mode.
Reading 42256 is settled. Writing it has no effect
([T4](#t4-42256-as-the-rollback-2026-12-19)).

Time per unit with the defaults (block 64, pause 50 ms): 157 requests if the
whole range is readable, about 16 s at 50 ms round trip. A fully refused block
of 64 costs 79 requests, so a range that is mostly unimplemented takes up to
about 12 300 requests: about 20 min at 50 ms round trip, longer behind the
logger (units 5, 6) where each request crosses to the cabinet. The round
trips on site are not measured yet.

## Adding control to the driver later

Not planned: the [decision](#decision-2026-12-19-tou-no-writes-from-gok) of
2026-12-19 keeps gok read-only on this site, and option B below is not feasible
(no Modbus path back to self-consumption). Kept for reference. The mapping for
control, on top of the read-only driver:

| `driver.Driver` | Huawei (option B) |
|---|---|
| `Status()` | 40515 SOC, 40482 → `RemainingCapacityWh`, 40392 → `PacTotalW` (after the sign check), meter 32278 for grid / consumption |
| `StartDischarge(p)` / `StartCharge(p)` | 40381 = +p / −p in 0.1 kW, capped by 40697 / 40412 and the grid limits; read 40738 back, since out-of-range writes are dropped silently |
| `StopDischarge()` / `StopCharge()` | 40381 = 0 |
| `SwitchOperatingModeToManual` / `…ToAuto` | 41889 = 4 / 6, if open question 2 confirms it; otherwise no-ops |

Under option A there is no "auto" to return to, so the driver would have to run
its own self-consumption loop from meter 32278. That is a much larger piece of
work, and the main reason B is preferred.

Two frictions remain:

- The driver needs a background refresh of 40381 (open question 3). It must also
  write 0 on shutdown, even though the logger fallback covers crashes.
- `entity.SystemStatus` is the raw Sonnen JSON DTO. Only eight of its fields are
  read anywhere (`USOC`, `RSOC`, `RemainingCapacityWh`, `PacTotalW`,
  `BatteryCharging`, `BatteryDischarging`, `OperatingMode`, `ConsumptionW`, the
  last being telemetry only), so the Huawei mapping is small. Still, the type will
  keep getting more awkward with each vendor added.
