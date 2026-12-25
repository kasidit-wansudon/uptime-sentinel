# uptime-sentinel

Checks your websites and ports, keeps the history, and shows what broke when. One Go
program with the Vue dashboard inside and an SQLite file next to it. Messages go to
Slack or DingTalk.

![Dashboard: five services on one time axis, a line marks a moment in which two of them were down](docs/dashboard.jpg)

<sup>Made-up services and data. The hatched part is time without checks.</sup>

All services share one time axis. Move over it, and the line shows the same moment for
each of them: here the shop became slow while the database and the API were down.

## Quick start

With Go 1.26 and Node 22:

```bash
git clone https://github.com/kasidit-wansudon/uptime-sentinel
cd uptime-sentinel
cp config.yaml.example config.yaml

(cd frontend && npm ci && npm run build)
go build ./cmd/sentinel
./sentinel
```

Open <http://127.0.0.1:8080>. Or with Docker:

```bash
cp config.yaml.example config.yaml
docker compose up -d
```

`sentinel -help` lists the three options: `-config`, `-data` and `-listen`.

## Configuration

```yaml
# config.yaml
interval: 60s
failures: 2              # in a row, until there is an incident
alert_cooldown: 10m
keep_checks: 720h        # for the latency charts

services:
  - name: "Production API"
    url: "https://api.example.com/health"
    method: GET          # or HEAD
    expect_status: 200
    timeout: 10s
    alerts: [slack, dingtalk]

  - name: "MySQL Port"
    type: tcp
    host: "db.example.com:3306"
    interval: 15s
    timeout: 5s
    alerts: [dingtalk]

alerts:
  slack:
    webhook_url: "${SLACK_WEBHOOK}"
  dingtalk:
    webhook_url: "${DINGTALK_WEBHOOK}"
    secret: "${DINGTALK_SECRET}"
```

`${NAME}` is taken from the environment, in `url`, `webhook_url` and `secret`. A service
keeps its history as long as it keeps its `name`. Restart the program after a change.

## What the numbers mean

**Uptime is measured in time, not in checks.** A state lasts from one check to the next.
If checks are missing for more than two intervals, because this program was stopped or
the laptop slept, that time is *unknown*: it is hatched on the dashboard and counts
neither as up nor as down. Percentages are rounded down, so 100 % means that no
downtime is known.

**An incident** begins with the first failed check, as soon as `failures` of them came in
a row, and ends with the first good one. It stays open across restarts of
uptime-sentinel. A single failed check costs uptime but makes no incident.

**Alerts** are written into the database in the same transaction as the incident, and
sent from there:

- If the program dies between the two, the message is sent after the restart. If it dies
  in the middle of sending, you may get it twice.
- A chat that does not answer is tried again after 10 seconds, then in growing steps of
  up to 10 minutes, for about half a day.
- After a "down" the next one about the same service waits for `alert_cooldown`. If the
  service is back before that, neither "down" nor "up" is sent.
- Messages about one service keep their order. While an "up" is being repeated, the
  "down" of the next incident waits behind it.

The incidents page shows whether each message was delivered.

## API

| Method | Endpoint | |
|---|---|---|
| GET | `/api/services` | All services with status and uptime |
| GET | `/api/services/{id}` | One of them |
| GET | `/api/services/{id}/history?range=24h` | Latency in up to 144 steps, and the timeline; `24h`, `7d` or `30d` |
| GET | `/api/incidents?limit=50&before=ID` | Newest first, at most 200 at once |
| GET | `/api/incidents/{id}` | With its alerts |
| GET | `/api/stats/overview` | Counts |
| GET | `/api/events` | Server-sent events: `service`, after every check |

```json
{
  "services": [{
    "id": 1, "name": "Production API", "target": "https://api.example.com/health",
    "status": "up", "latency_ms": 45, "status_code": 200, "checked_at": "2026-12-25T10:00:00Z",
    "uptime_24h": 99.8, "uptime_7d": 99.95, "uptime_30d": 99.95,
    "last_incident": "2026-12-20T10:00:00Z", "open_incident": null
  }]
}
```

`status` is `up`, `down`, `timeout`, or `unknown` if the last check is too old to say
anything about now. The target is shown without user, password and query.

## Limits

- One instance, one place. It cannot tell a broken service from its own broken network.
  To notice that uptime-sentinel itself is down, you need something else.
- No login. It listens on 127.0.0.1; put a proxy with a password in front.
- HTTP checks look at the status, not at the content. For probes that log in to MySQL,
  PostgreSQL or Redis see [go-health-checker](https://github.com/kasidit-wansudon/go-health-checker).
- One message per incident, one every 3.5 seconds, because DingTalk blocks a robot
  after 20 in a minute. If a hundred services fail together, that takes six minutes.
- Slack and DingTalk were tested with fakes built after their documentation, not with
  real accounts. The Docker image has not been built yet; its steps are those of the
  quick start.
- If the system clock jumps ahead and is set back, the history stands still until the
  real time has caught up.

## Development

```bash
go test -race ./...
cd frontend
npm test
npm run dev
```

`npm run dev` serves the dashboard with reload and uses the API on port 8080.

The tests cover gaps, restarts in the middle of an incident, a clock that is set back,
two processes on one database, and alerts whose fate is uncertain.

## License

[MIT](LICENSE)
