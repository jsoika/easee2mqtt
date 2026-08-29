# Third party notices

easee2mqtt is MIT licensed (see `LICENSE`). This file lists the third party work
it builds on and reproduces the licence texts that require it.

## Ported behaviour and constants

The Easee cloud backend (`src/easee`, and the Easee specific parts of
`src/bridge`) ports **behaviour and constants** — not source code — from two
projects that have been running against the Easee cloud API for years:

- **[nordicopen/pyeasee](https://github.com/nordicopen/pyeasee)** — MIT
- **[nordicopen/easee_hass](https://github.com/nordicopen/easee_hass)** — MIT

Both are MIT licensed, which is compatible with this project's MIT licence; the
copyright notice below is reproduced to satisfy that licence.

What was taken, and where it lives here:

| What | Source | Here |
|---|---|---|
| Stream message format `{mid, id, dataType, value}`, `value` always a string; dataType 2 = bool, 3 = double, 4 = int | `pyeasee/utils.py: convert_stream_data` | `bridge.ConvertStreamValue` |
| Observation IDs and their meaning | `pyeasee/const.py: ChargerStreamData` | `bridge.Obs*` constants |
| Full charger operating mode table, including the 100- and 150-ranges | `pyeasee/charger.py: STATUS` | `bridge.MapOpMode` |
| Setting the current through the command endpoint with a time to live | `pyeasee/charger.py: set_dynamic_charger_current` | `easee.Client.sendDynamicCurrent` |
| Rate limits: 500 requests / 300 s general, 10 / 3600 s for site endpoints | `pyeasee/throttler.py`, `pyeasee/easee.py` | `bridge.GeneralRequestLimit`, `bridge.SiteRequestLimit` |
| Reconnect backoff: +30 s per failure, capped at 300 s, reset on connect | `pyeasee/easee.py: SR_MIN/INC/MAX_BACKOFF` | `bridge.StreamBackoff` |
| Re-subscribing in the connection open callback | `pyeasee/easee.py: _sr_open_cb` | `easee.stream.afterConnect` |
| `CommandResponse` hub event as the command acknowledgement | `pyeasee/easee.py` | `easee.receiver.CommandResponse` |
| Token refresh with a full re-login as fallback | `pyeasee/easee.py: _refresh_token` | `easee.session.renewLocked` |
| HTTP status code to message mapping, `retry-after` on 429 | `pyeasee/easee.py: raise_for_status`, `TooManyRequestsException` | `bridge.DescribeAPIError`, `bridge.ParseRetryAfter` |
| Offline detection from `latestPulse`, threshold 17 minutes | `easee_hass/controller.py: check_latest_pulse`, `OFFLINE_DELAY` | `config.DefaultEaseeOfflineDelay`, `bridge.AssessFreshness` |
| Supplementary state polling next to the stream | `easee_hass: SCAN_INTERVAL_STATE_SECONDS` | `easee.Backend.refreshAll` |

Every one of these carries a comment in the code naming its source file and
symbol, so the origin stays visible where the value is used and not only here.

### MIT License (nordicopen/pyeasee, nordicopen/easee_hass)

```
MIT License

Copyright (c) 2020 Nordic Open Source

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.
```

## Go dependencies

| Module | Licence | Used for |
|---|---|---|
| [github.com/eclipse/paho.mqtt.golang](https://github.com/eclipse/paho.mqtt.golang) | EPL-2.0 / EDL-1.0 | MQTT client |
| [github.com/philippseith/signalr](https://github.com/philippseith/signalr) | MIT | SignalR client for the Easee stream |

Their full licence texts ship with the modules in the Go module cache and in any
vendored build.

## Not affiliated with Easee

This project is an independent integration. It is not built, endorsed or
supported by Easee AS. "Easee" is used only to name the hardware and the API this
software talks to.
