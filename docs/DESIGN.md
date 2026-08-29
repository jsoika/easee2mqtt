# Design notes

Background and rationale for decisions that the [README](../README.md) only
states. Read this if you want to know *why*, or before changing one of these
knobs.

## Keeping the state fresh

Every state topic is re-sent every `MQTT_REPUBLISH_INTERVAL` (default 15 s), not
only when something changes. The bridge is event driven: during a steady charge
nothing changes for hours, and evcc marks a value that has not arrived within
its `timeout` as outdated and stops the loadpoint. Set the evcc `timeout` to a
few multiples of the republish interval (the example in the README uses 2m
against the 15 s default) — long enough to bridge a lost message, short enough to
notice a dead bridge.

When a charger cannot be reached, the bridge publishes `status: B`,
`enabled: false`, `power: 0` and `available: false`, and the periodic republish
keeps sending that until the charger is back. `maxcurrent` is deliberately kept —
it is what gets re-applied once the charger returns, without the controller
having to write it again.

There are two separate freshness signals, and they are not interchangeable.

| Signal | Threshold | Meaning |
|---|---|---|
| Stream dead or silent | `EASEE_STALE_AFTER`, default 20 min | the bridge is not hearing from the cloud, so it has no idea what the charger is doing |
| Charger's own pulse too old | `EASEE_OFFLINE_DELAY`, default 17 min | the cloud is fine, the charger has gone quiet |

The 17 minutes are deliberately slow: an Easee pulses at its leisure, and a
shorter threshold produces false alarms on a charger that works perfectly well.
The stream timeout is the fast signal that covers the same failure from the other
side. Collapsing the two into one timeout means picking between false alarms and
slow detection; keeping them apart gives both.

### Status mapping

`status` is derived from observation 109 `chargerOpMode`:

| Op mode | Easee name | MQTT status | `enabled` |
|---|---|---|---|
| 1 | `DISCONNECTED` | `A` | false |
| 2 | `AWAITING_START` (paused) | `B` | false |
| 3 | `CHARGING` | `C` | true |
| 4 | `COMPLETED` | `B` | true |
| 6 | `READY_TO_CHARGE` | `B` | true |
| 7, 8 | `AWAITING_AUTHORIZATION`, `DE_AUTHORIZING` | `B` | false |
| 103 | `AWAITING_LOAD_BALANCING` | `B` | false |
| 105, 106 | `AWAITING_SMART_START`, `AWAITING_SCHEDULED_START` | `B` | false |
| 108 | `PAUSED_DUE_TO_EQUALIZER` | `B` | false |
| 0, 102 | `OFFLINE` | `B` | false |
| 5, 157–161 | faults, PEN fault among them | `B` | false |

`enabled` follows the mode the charger reports, never the last value a controller
wrote: a charger held back by its own load balancing is not enabled, however
recently somebody asked for it. An unknown mode yields `B` and a warning carrying
the raw value — reporting `A` or `C` for a mode nobody has mapped would invite a
controller to start a session the charger has no intention of running.

evcc's `api.ChargeStatus` only defines `A`, `B` and `C` — there is no fourth
letter for "cannot charge". Publishing anything else makes evcc's status read
fail outright with `invalid status: X` instead of degrading gracefully, so a
charger that cannot charge is always reported as `B` here, never a letter evcc
does not know.

### Non-command topics

`maxcurrent` (without the `set/` prefix) is **not a command topic** and evcc does
not read it. Write commands to `set/maxcurrent`, never to this one. It reports
the limit the **charger has confirmed** (observation 48 `dynamicChargerCurrent`),
not the one that was requested. If a command is refused, this topic keeps
showing the old value — which is the point: a topic showing the wish rather
than the fact is how a controller ends up regulating into the void.

`available` is **not usable by evcc** either: the custom charger only supports
`status`, `enabled`, `enable`, `maxcurrent`, `power`, `energy`, `phases`,
`currents`, `voltages`, `soc` and `limitsoc`. It exists for consumers such as
Home Assistant. Do not build a safety assumption on it — for evcc, a charge
point the bridge cannot reach is signalled by `enabled=false` and `power=0` on
`status` `B`.

`energy` is the energy of the current session in kWh, read directly from
observation 121 `sessionEnergy`.

## Credentials

These are your **Easee account** credentials, with full access to every charger
on the account. Easee offers no device scoped token for home owners: there is no
way to hand this bridge less authority than your own login has. Treat the
instance accordingly.

- Credentials are read from the environment or from a file, never from command
  line arguments — those are readable in the process list of the whole host.
- The password and both tokens exist only in memory. Nothing is written to disk,
  and no log line contains them at any level, not even `debug`, and not inside a
  wrapped error. Failed API calls report the status code and a fixed message; the
  response body is drained and discarded, because the login and refresh endpoints
  answer with tokens.
- Prefer `EASEE_PASSWORD_FILE` with a Docker secret or a mounted file over
  `EASEE_PASSWORD`: an environment variable is visible to anything that can read
  `/proc/<pid>/environ` and shows up in `docker inspect`.
- Easee's terms allow home owners to integrate their own chargers for private
  use. They do not allow commercial use of the API, and they do not allow handing
  your credentials to a third party. Running this bridge yourself on your own
  hardware is the intended shape; giving your Easee login to somebody else's
  hosted service is not.

## Write sparsity and the rate limit

The cloud API allows 500 requests per 300 s in general and 10 per hour for the
site endpoints, so the bridge treats every avoidable write as a bug rather than a
blemish:

- Site data is read once at start and remembered for the process lifetime.
- A setpoint change below `EASEE_CURRENT_STEP` is not written at all — no vehicle
  can tell 15.8 A from 16 A.
- Two writes never happen closer together than `EASEE_WRITE_INTERVAL`. Setpoints
  arriving inside that window are **dropped, not queued**: by the time the wait
  is over, a regulating controller has produced several newer ones, and replaying
  an old value would drive the charger somewhere nobody wants any more. The
  latest value always wins.
- A `429` is honoured through its `retry-after` header rather than a guessed
  wait — blind retries extend a lockout instead of ending it.

In practice a hundred setpoint changes within ten seconds cost at most three
requests, and the charger ends on the last value that was asked for.

## `EASEE_CURRENT_TTL` — the dead man's switch

Every current setpoint is sent with a time to live. If this bridge dies, the
charger drops the setpoint after that time and falls back to its own
configuration instead of holding whatever value happened to be in force — a
6 A limit stuck forever because a container was killed is a real failure mode.
While the bridge runs it rewrites the setpoint every half TTL, so a single failed
renewal does not let it expire.

Setting `EASEE_CURRENT_TTL=0` sends setpoints without an expiry. The bridge logs
a warning at start when you do; the risk is yours to take, and it is the one
described above.

## `EASEE_START_CURRENT_WORKAROUND`

Easee's firmware delays a session started at 6 A by roughly five minutes — the
same quirk evcc works around in its own Easee charger. When a session is being
started and the controller asked for less than 7 A, the bridge writes 7 A first
and lets the normal regulation take it down afterwards. Set this to `false` if
your firmware no longer has the quirk and you would rather not see the brief
jump.

## Health

`/healthz` answers `200` only while everything the bridge needs is in place, and
`503` otherwise: the broker connection of every charger is open, the Easee access
token is valid, and the cloud stream is connected.

**A single charger that has gone offline never makes the bridge unhealthy.** An
unplugged or sleeping wallbox is normal operation and shows up in that charger's
own `status` and `available` topics, not in the health of the process.

The container healthcheck calls the binary with `-healthcheck`, because the
distroless image has no shell.

## Project layout

```
cmd/easee2mqtt/      entry point, wiring, /healthz
src/config/     environment configuration
src/backend/    the Backend interface and the MQTT command router
src/easee/      Easee cloud backend, REST and SignalR (I/O)
src/mqtt/       broker connection (I/O), one per charger
src/publisher/  state merge, topic mirroring, republish
src/bridge/     all translation and decision logic, pure functions only
```

`src/easee` implements `backend.Backend` and fills `bridge.State`;
everything above that seam — merging, formatting, the republish, the last will,
the command topics — is generic and does not know it is talking to Easee
specifically. That boundary is what would let a second backend plug in without
touching anything above it — see [History](#history-the-ocpp-backend) for why
OCPP isn't that second backend today.

`src/bridge` contains no I/O by design. Status and operating mode mapping,
unit conversion, the write coalescing, the rate limit window, the reconnect
backoff and the freshness verdict are plain functions over plain values, with
time passed in rather than read from the clock, so all of it is unit tested
without a single mock. Per charger state that is not translation — the last
written setpoint — stays in the backend that owns it.

## History: the OCPP backend

An earlier version of this bridge also spoke local OCPP 1.6J directly to the
wallbox, no cloud involved. It worked for status, start and stop — but not for
current control: an Easee Home on firmware 343 reports
`SupportedFeatureProfiles = "Core,RemoteTrigger"`, no `SmartCharging`, and none
of the documented vendor current keys. Easee documents the same gap for its
whole OCPP beta. Without current control there is no solar surplus charging,
which is the reason this bridge exists in the first place, so the OCPP backend
did not make it into this repository. It lives on an unpublished
`archive/ocpp-implementation` branch and can come back if Easee's firmware ever
grows a real `SmartCharging` profile.
