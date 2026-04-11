# uptime-sentinel

Multi-endpoint uptime monitoring with a Vue 3 dashboard, incident timeline, and Slack/DingTalk alerts.

[![Go Version](https://img.shields.io/badge/Go-1.21+-blue)](https://golang.org)
[![Vue](https://img.shields.io/badge/Vue-3-green)](https://vuejs.org)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](LICENSE)

## Features

- HTTP and TCP endpoint monitoring
- Configurable check intervals
- Incident detection and resolution tracking
- 24h/7d/30d uptime percentage calculation
- Response time history charts
- Slack and DingTalk alert notifications
- Alert deduplication (no spam)
- Vue 3 dashboard with real-time updates

## Quick Start

```bash
# Using Docker Compose
cp config.yaml.example config.yaml
docker compose up -d
```

## Configuration

```yaml
# config.yaml
interval: 60s
alert_cooldown: 10m

services:
  - name: "Production API"
    url: "https://api.example.com/health"
    method: GET
    expect_status: 200
    timeout: 10s
    alerts: [slack, dingtalk]

  - name: "Admin Panel"
    url: "https://admin.example.com"
    timeout: 15s
    alerts: [slack]

  - name: "MySQL Port"
    type: tcp
    host: "db.example.com:3306"
    timeout: 5s
    alerts: [dingtalk]

alerts:
  slack:
    webhook_url: "${SLACK_WEBHOOK}"
    channel: "#alerts"
  dingtalk:
    webhook_url: "${DINGTALK_WEBHOOK}"
    secret: "${DINGTALK_SECRET}"
```

## Database Schema

```sql
CREATE TABLE monitored_services (
    id              INT UNSIGNED AUTO_INCREMENT PRIMARY KEY,
    name            VARCHAR(100) NOT NULL UNIQUE,
    type            ENUM('http','tcp') NOT NULL DEFAULT 'http',
    target          VARCHAR(500) NOT NULL,
    interval_sec    INT          NOT NULL DEFAULT 60,
    timeout_sec     INT          NOT NULL DEFAULT 10,
    is_active       TINYINT(1)   NOT NULL DEFAULT 1
) ENGINE=InnoDB;

CREATE TABLE check_results (
    id              BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY,
    service_id      INT UNSIGNED  NOT NULL,
    status          ENUM('up','down','timeout') NOT NULL,
    latency_ms      INT,
    status_code     SMALLINT,
    error_message   VARCHAR(500),
    checked_at      DATETIME      NOT NULL DEFAULT CURRENT_TIMESTAMP,
    INDEX idx_service_checked (service_id, checked_at),
    FOREIGN KEY (service_id) REFERENCES monitored_services(id)
) ENGINE=InnoDB;

CREATE TABLE incidents (
    id              INT UNSIGNED AUTO_INCREMENT PRIMARY KEY,
    service_id      INT UNSIGNED  NOT NULL,
    started_at      DATETIME      NOT NULL,
    resolved_at     DATETIME,
    duration_min    INT           AS (TIMESTAMPDIFF(MINUTE, started_at, resolved_at)) VIRTUAL,
    cause           VARCHAR(500),
    is_resolved     TINYINT(1)    NOT NULL DEFAULT 0,
    INDEX idx_service_resolved (service_id, is_resolved),
    FOREIGN KEY (service_id) REFERENCES monitored_services(id)
) ENGINE=InnoDB;
```

## Backend API

| Method | Endpoint | Description |
|--------|----------|-------------|
| GET | `/api/services` | List all services with current status |
| GET | `/api/services/{id}` | Service detail + uptime stats |
| GET | `/api/services/{id}/history` | Check history |
| GET | `/api/incidents` | List incidents |
| GET | `/api/incidents/{id}` | Incident detail |
| GET | `/api/stats/overview` | Dashboard summary stats |

### Status Response

```json
{
  "services": [{
    "id": 1,
    "name": "Production API",
    "status": "up",
    "latency_ms": 45,
    "uptime_24h": 99.8,
    "uptime_7d": 99.95,
    "last_incident": "2026-04-01T10:00:00Z"
  }]
}
```

## Project Structure

```
uptime-sentinel/
├── backend/
│   ├── cmd/sentinel/main.go
│   ├── checker/
│   ├── alerter/
│   ├── storage/
│   └── api/
├── frontend/         # Vue 3 SPA
│   └── src/
│       ├── views/Dashboard.vue
│       ├── views/Incidents.vue
│       └── components/
└── docker-compose.yml
```

## Related Projects

- [go-health-checker](https://github.com/kasidit-wansudon/go-health-checker)
- [log-aggregator](https://github.com/kasidit-wansudon/log-aggregator)

## License

MIT
