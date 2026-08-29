# easee2mqtt

Puts an Easee wallbox onto MQTT — built for [evcc](https://evcc.io)'s free
`type: custom` MQTT charger, usable with anything else that speaks MQTT.

```
Easee Cloud ──SignalR/REST──▶ easee2mqtt ──MQTT──▶ evcc / Home Assistant / …
```

## Why

evcc's native `ocpp` and `easee` chargers are both sponsor-only — they need an
evcc sponsor token. The `type: custom` charger with the MQTT plugin has no such
gate. easee2mqtt takes the wallbox protocol off evcc's hands and exposes it as a
handful of MQTT topics, so a plain `type: custom` charger is enough to control
it. No sponsor token, no vendor API key.

## Features

- Login with your Easee account, background token refresh, full re-login on refusal
- Serves every charger on the account, or just the ids in `EASEE_CHARGERS`
- Live state over the SignalR stream, plus a REST read per charger at start and after each reconnect
- Current control with a time-to-live, so the charger falls back on its own if the bridge dies
- Start/stop, per-phase currents and voltages, session power and energy
- Write coalescing and a rate limiter, so a regulating controller can't exhaust the API budget

Out of scope on purpose: charging/weekly schedules, Equalizer, RFID and
authorization, cost calculation, LED control, EaseeLink, phase switching (1p/3p),
and more than one Easee account per instance.

## Quick start

### Docker

Pre-built multi-arch image (`linux/amd64`, `linux/arm64`) on Docker Hub:
[`jsoika/easee2mqtt`](https://hub.docker.com/r/jsoika/easee2mqtt).

```sh
cp docker-compose.example.yml docker-compose.yml
# edit the environment block, then:
docker compose up -d
```

Or without compose:

```sh
docker run -d --name easee2mqtt \
  -e MQTT_BROKER=tcp://192.168.1.10:1883 \
  -e EASEE_USERNAME=you@example.com \
  -e EASEE_PASSWORD=your-easee-password \
  -e EASEE_MAX_CURRENT=16 \
  -p 8080:8080 \
  jsoika/easee2mqtt:latest
```

### From source

```sh
go build ./cmd/easee2mqtt
MQTT_BROKER=tcp://127.0.0.1:1883 \
  EASEE_USERNAME=you@example.com \
  EASEE_PASSWORD_FILE=/run/secrets/easee_password \
  EASEE_MAX_CURRENT=16 \
  ./easee2mqtt
```

`/healthz` on `HEALTH_LISTEN_ADDR` (default `:8080`) reports `200` only while the
broker, the Easee token and the cloud stream are all up. A single offline charger
does not make the bridge unhealthy.

## Configuration

Environment variables only.

| Variable | Default | Meaning |
|---|---|---|
| `MQTT_BROKER` | **required** | broker URL, e.g. `tcp://192.168.1.10:1883` |
| `MQTT_USERNAME` / `MQTT_PASSWORD` | empty | broker credentials |
| `MQTT_CLIENT_ID_PREFIX` | `easee2mqtt` | client id prefix, charger id is appended |
| `MQTT_TOPIC_PREFIX` | `easee2mqtt` | root of the topic tree, may contain slashes, no wildcards |
| `MQTT_REPUBLISH_INTERVAL` | `15s` | how often the known state is re-sent, `0` disables it |
| `HEALTH_LISTEN_ADDR` | `:8080` | address of `/healthz` |
| `LOG_LEVEL` | `info` | `debug`, `info`, `warn`, `error` |
| `EASEE_USERNAME` | **required** | login of your Easee account |
| `EASEE_PASSWORD` | **required** | password; prefer `EASEE_PASSWORD_FILE` where you can |
| `EASEE_PASSWORD_FILE` | empty | path to a file holding the password, e.g. a Docker secret. Mutually exclusive with `EASEE_PASSWORD` |
| `EASEE_MAX_CURRENT` | **required** | rated current of your **installation** in A. No default |
| `EASEE_CHARGERS` | all | comma separated charger ids to serve; empty means every charger of the account |
| `EASEE_MIN_CURRENT` | `6` | lowest current a setpoint is clamped to |
| `EASEE_WRITE_INTERVAL` | `5s` | shortest gap between two current writes |
| `EASEE_CURRENT_STEP` | `0.5` | smallest change in A worth a write; `0` writes every change |
| `EASEE_STALE_AFTER` | `20m` | stream silence after which the state counts as outdated |
| `EASEE_OFFLINE_DELAY` | `17m` | age of the charger's own pulse after which it counts as offline |
| `EASEE_CURRENT_TTL` | `30m` | how long the charger keeps a setpoint before dropping it; `0` means no expiry |
| `EASEE_START_CURRENT_WORKAROUND` | `true` | start a session at 7 A instead of 6 A to dodge a firmware delay |

An unknown id in `EASEE_CHARGERS` stops the start and the message names the ids
the account owns.

`EASEE_USERNAME` / `EASEE_PASSWORD` are your full Easee account login — Easee has
no device-scoped token. See [DESIGN.md](docs/DESIGN.md#credentials) for how they
are handled and why `EASEE_PASSWORD_FILE` is preferred. The rate limiter, the
`EASEE_CURRENT_TTL` dead man's switch and the start-current workaround are
explained there too.

## MQTT topics

`<id>` is the charger id (the serial). The `easee2mqtt` prefix is the default,
change it with `MQTT_TOPIC_PREFIX`.

| Topic | Direction | Type | Content |
|---|---|---|---|
| `easee2mqtt/<id>/status` | publish | string | `A` / `B` / `C` |
| `easee2mqtt/<id>/enabled` | publish | bool | charging permitted right now |
| `easee2mqtt/<id>/power` | publish | number (W) | active power |
| `easee2mqtt/<id>/energy` | publish | number (kWh) | session energy |
| `easee2mqtt/<id>/available` | publish (LWT) | bool | bridge and charger reachable |
| `easee2mqtt/<id>/maxcurrent` | publish | number (A) | current limit the charger has confirmed |
| `easee2mqtt/<id>/currents/l1..l3` | publish | number (A) | per phase current |
| `easee2mqtt/<id>/voltages/l1..l3` | publish | number (V) | per phase voltage against neutral |
| `easee2mqtt/<id>/set/enable` | subscribe | bool | start / stop charging |
| `easee2mqtt/<id>/set/maxcurrent` | subscribe | number (A) | current limit |

- All published topics are retained.
- A topic only appears once the bridge has a value for it — an absent topic is
  honest, a `0` is not.
- `maxcurrent` (no `set/`) is **not a command topic**: it reports the limit the
  charger confirmed, not the one requested. Write to `set/maxcurrent`.
- `available` is for consumers like Home Assistant; evcc's custom charger cannot
  read it. For evcc, an unreachable charger shows as `status: B`,
  `enabled: false`, `power: 0`.
- `status` is always `A`, `B` or `C` — evcc has no letter for "cannot charge".

Every state topic is re-sent every `MQTT_REPUBLISH_INTERVAL` (default 15 s), so
downstream consumers can treat a value that has not arrived within a few
intervals as stale. The op-mode → status table and the two staleness signals
(`EASEE_STALE_AFTER`, `EASEE_OFFLINE_DELAY`) are in
[DESIGN.md](docs/DESIGN.md#keeping-the-state-fresh).

## evcc configuration

Ready to copy into `evcc.yaml`. Replace `EH000000` with your charger serial and
the leading `easee2mqtt` with your `MQTT_TOPIC_PREFIX` if you changed it. evcc
needs its own `mqtt:` section pointing at the same broker.

```yaml
mqtt:
  broker: 192.168.1.10:1883
  # user: evcc
  # password: secret

chargers:
  - name: wallbox
    type: custom
    # required: charging state A..C
    status:
      source: mqtt
      topic: easee2mqtt/EH000000/status
      timeout: 2m
    # required: is charging enabled?
    enabled:
      source: mqtt
      topic: easee2mqtt/EH000000/enabled
      timeout: 2m
    # required: enable/disable charging
    enable:
      source: mqtt
      topic: easee2mqtt/EH000000/set/enable
      payload: ${enable}
    # required: charging current in A
    maxcurrent:
      source: mqtt
      topic: easee2mqtt/EH000000/set/maxcurrent
      payload: ${maxcurrent:%d}
    # optional: charging power in W
    power:
      source: mqtt
      topic: easee2mqtt/EH000000/power
      timeout: 2m
    # optional: session energy in kWh
    energy:
      source: mqtt
      topic: easee2mqtt/EH000000/energy
      timeout: 2m
    # optional: per phase currents and voltages
    currents:
      - source: mqtt
        topic: easee2mqtt/EH000000/currents/l1
        timeout: 2m
      - source: mqtt
        topic: easee2mqtt/EH000000/currents/l2
        timeout: 2m
      - source: mqtt
        topic: easee2mqtt/EH000000/currents/l3
        timeout: 2m
    voltages:
      - source: mqtt
        topic: easee2mqtt/EH000000/voltages/l1
        timeout: 2m
      - source: mqtt
        topic: easee2mqtt/EH000000/voltages/l2
        timeout: 2m
      - source: mqtt
        topic: easee2mqtt/EH000000/voltages/l3
        timeout: 2m
```

The `timeout` values track `MQTT_REPUBLISH_INTERVAL`, not how talkative your
wallbox is: `2m` is eight missed republishes at the 15 s default. Raise both
together if you widen the interval, and drop the `timeout` lines entirely if you
set `MQTT_REPUBLISH_INTERVAL=0`. A second wallbox is a second `chargers:` entry
with its own id in the topics.

## Troubleshooting

**evcc says "charger status: outdated".** The `timeout` in the evcc plugin is
shorter than `MQTT_REPUBLISH_INTERVAL`, or the republish is switched off.

## How it works

```
cmd/easee2mqtt/      entry point, wiring, /healthz
src/config/     environment configuration
src/backend/    the Backend interface and the MQTT command router
src/easee/      Easee cloud backend, REST and SignalR (I/O)
src/mqtt/       broker connection (I/O), one per charger
src/publisher/  state merge, topic mirroring, republish
src/bridge/     translation and decision logic, pure functions only
```

`src/easee` implements `backend.Backend`; everything above that seam is
generic and does not know it is talking to Easee. `src/bridge` is pure
functions with time passed in, unit tested without mocks. Full rationale,
including the shelved OCPP backend, is in [DESIGN.md](docs/DESIGN.md).


## Acknowledgements

The Easee cloud backend leans on
[nordicopen/pyeasee](https://github.com/nordicopen/pyeasee) and
[nordicopen/easee_hass](https://github.com/nordicopen/easee_hass) (both MIT) for
the observation ids, the operating-mode table, the real rate limits, the
reconnect backoff and the 17-minute offline threshold. Behaviour and constants
are ported, not source code, and every ported value is marked in the code. See
[THIRD-PARTY.md](THIRD-PARTY.md).

## License

MIT, see [LICENSE](LICENSE). Third party notices are in
[THIRD-PARTY.md](THIRD-PARTY.md).
