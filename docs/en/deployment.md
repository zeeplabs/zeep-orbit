---
title: Deployment
---

# Deployment

## Docker (standalone)

```bash
docker pull ghcr.io/zeeplabs/zeep-orbit:latest

docker run -d \
  --name zeep-orbit \
  -p 8080:8080 \
  -e DATABASE_URL=postgres://user:pass@host:5432/db \
  -e DASHBOARD_BOOTSTRAP_SECRET=my-secret \
  ghcr.io/zeeplabs/zeep-orbit:latest
```

> If PostgreSQL runs on the host machine, use `host.docker.internal` instead of `localhost`.

## EasyPanel

Zeep Orbit can be installed on EasyPanel as an **App - Docker Image**.

### Step by step

1. In EasyPanel, go to **Apps** → **Create App**
2. Choose **Docker Image**
3. Fill in the fields:

| Field | Value |
|-------|-------|
| Name | `zeep-orbit` |
| Image | `ghcr.io/zeeplabs/zeep-orbit:latest` |
| Port | `8080` |
| Protocol | `HTTP` |

4. Under **Environment**, add:

```dotenv
DATABASE_URL=postgres://user:pass@postgres:5432/zeep
DASHBOARD_BOOTSTRAP_SECRET=your-secret-key-here
```

5. Under **Database**, add a **PostgreSQL** service as a dependency
6. Create the app

The PostgreSQL URL usually follows this pattern:
```
postgres://<project>_<user>:<password>@postgres:5432/<project>_<database>
```

### Using Google OAuth (optional)

To enable Google login on the dashboard, also add:

```dotenv
GOOGLE_CLIENT_ID=your-client-id
GOOGLE_CLIENT_SECRET=your-client-secret
GOOGLE_REDIRECT_URL=https://your-domain.com/dashboard/api/auth/google/callback
```

> Google credentials can also be set in the dashboard UI under **Settings → Google OAuth**.

## Kubernetes (Helm)

```bash
helm repo add zeeplabs https://zeeplabs.github.io/zeep-orbit/helm
helm install zeep-orbit zeeplabs/zeep-orbit \
  --set secrets.databaseUrl=postgres://... \
  --set secrets.dashboardBootstrapSecret=my-secret \
  --set 'secrets.apps.myapp.jwtSecret=...'
```

## Multiple replicas

Orbit runs with several replicas behind a load balancer with no sticky sessions (the chart defaults to `replicaCount: 2`). What each replica needs to know:

### Change propagation

Each pod keeps the apps, tables and system configuration in memory. Every write that changes that state (dashboard, MCP, AI chat or manual SQL on `zeep_system`) increments `zeep_system.state_version` through a trigger. Each pod reads that version every 2s and reloads when it changes.

- A change made on one pod reaches the others within about 2s.
- If a pod receives a request for an app or table it does not know yet, it syncs right away (at most once per second) before answering 404.
- Revoking a token or rotating an app's `jwt_secret` takes effect on all pods within the same window.
- Boot fails if the initial configuration cannot be loaded. Before, the pod started with no statement timeout and with soft delete off.

### Probes

- `/health` (liveness) does not touch the database. A database outage does not restart the pods.
- `/ready` (readiness) pings the database with a 2s timeout and answers 503 if it fails. The pod leaves the Service until the database is back.

The chart and `k8s/deployment.yaml` already use `/ready` for readiness.

### Connections

Each pod opens up to `DB_MAX_CONNS` connections (default 10; in the chart, `database.maxConns`), plus one dedicated to the readiness probe and up to 4 from the webhook deduplication pool (opened on the first webhook with deduplication). Keep `replicas × (DB_MAX_CONNS + 5)`, counting the HPA maximum, under Postgres `max_connections`, minus what other clients use.

### Schema changes (DDL)

Creating or editing tables, columns, indexes, FKs, RLS and policies runs in one transaction per app, with a per-app lock shared across replicas. The wait for the lock is capped at 5s. If a long query or an open transaction holds the table, the API answers `409` with `table is busy with another operation, try again in a few seconds` and nothing is changed. The log records who held the lock (pid, state, backend type, timestamps and lock mode; never the query text, the user or the IP).

### Rate limit

The per-app rate limit is per pod. With N replicas, the effective limit is up to N × the configured value.

### Runbook: table creation or editing stuck

Run this **before** restarting the pods. A restart ends the session holding the lock and erases the evidence.

1. Check whether the problem is on one pod or on all of them. Test each pod directly (the label below is the chart's; with the `k8s/` manifests, use `-l app=zeep-orbit`):

   ```bash
   kubectl get pods -l app.kubernetes.io/name=zeep-orbit
   kubectl port-forward pod/<pod> 18080:8080
   curl -s localhost:18080/health   # apps loaded on this pod
   curl -s localhost:18080/ready
   ```

   If only one pod diverges (a different app count, 404 on an app that exists), check that the image is the same on all of them:

   ```bash
   kubectl get pods -l app.kubernetes.io/name=zeep-orbit \
     -o jsonpath='{range .items[*]}{.metadata.name}{"  "}{.status.containerStatuses[0].imageID}{"\n"}{end}'
   ```

2. Look for what is blocking, with a user allowed to see every session:

   ```sql
   SELECT pid, state, backend_type, xact_start, state_change, wait_event_type,
          pg_blocking_pids(pid) AS blocked_by, left(query, 80) AS query
   FROM pg_stat_activity
   WHERE datname = current_database()
     AND (cardinality(pg_blocking_pids(pid)) > 0 OR state = 'idle in transaction')
   ORDER BY xact_start;
   ```

   - `blocked_by` shows the pids holding the lock.
   - `idle in transaction` sessions with an old `xact_start` are the usual suspects: a forgotten open transaction holds locks indefinitely.

3. If there is a pooler (PgBouncer or similar) between Orbit and Postgres, run the same query on Postgres, not on the pooler, and check the pool mode. Orbit's DDL locks are per transaction and work in transaction mode.

4. End only the blocking session, after you understand what it is:

   ```sql
   SELECT pg_cancel_backend(<pid>);     -- cancels the query
   SELECT pg_terminate_backend(<pid>);  -- ends the session, if cancel is not enough
   ```

5. Repeat the operation in the dashboard. If it is still stuck, collect the `ddl lock timeout` logs from the pods before restarting anything.

## Docker Compose

```yaml
services:
  zeep:
    image: ghcr.io/zeeplabs/zeep-orbit:latest
    ports:
      - "8080:8080"
    environment:
      DATABASE_URL: postgres://zeep:zeep@db:5432/zeep?sslmode=disable
      DASHBOARD_BOOTSTRAP_SECRET: change-me
    depends_on:
      db:
        condition: service_healthy

  db:
    image: postgres:16-alpine
    environment:
      POSTGRES_USER: zeep
      POSTGRES_PASSWORD: zeep
      POSTGRES_DB: zeep
    healthcheck:
      test: ["CMD-SHELL", "pg_isready -U zeep"]
    volumes:
      - pgdata:/var/lib/postgresql/data

volumes:
  pgdata:
```
