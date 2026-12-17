# Event Ticket Reservation

Demonstration application for comparing concurrency-control strategies in PostgreSQL
(semestral project B6BPROJ6, CTU FEL). A ticket service written in Go sells general-admission
tickets and numbered seats using one of five strategies: pessimistic locking, optimistic locking,
Repeatable Read, Serializable and an atomic conditional update. A load generator simulates
the opening of sales and measures how each strategy behaves under load.

## Prerequisites

- Docker with Docker Compose
- Go 1.27 or newer
- Python 3 with pandas and matplotlib (only for the analysis of results)

## Quick start

Start PostgreSQL and the ticket service (`localhost:8080`) with one command:

```sh
docker compose up -d --build --wait
curl localhost:8080/admin/verify
```

`POOL_SIZE` for the containerised service is taken from the environment of `docker compose`
(default 20). `docker compose stop app` stops the service gracefully; `docker compose down`
stops everything and keeps the data.

## Database

PostgreSQL 18 listens on `127.0.0.1:5433` (user/password/database `tickets`). To start only
the database, for example to run the service with `go run` or to run the tests:

```sh
docker compose up -d --wait db
```

The first time the database volume is created, `docker/postgres-init.sh` creates a second
database `tickets_test` for the integration tests and applies the schema in `migrations/`
to both databases. Inspect it with:

```sh
docker compose exec db psql -U tickets -d tickets -c '\d'
```

After changing a file in `migrations/`, recreate the volume (this deletes all data):

```sh
docker compose down -v
docker compose up -d --wait
```

## Ticket service

Outside Docker (stop the `app` container first, it uses the same port):

```sh
docker compose stop app
go run ./cmd/server
```

Configuration through environment variables:

| Variable | Default | Meaning |
|----------|---------|---------|
| `ADDR` | `localhost:8080` | HTTP listen address |
| `DATABASE_URL` | `postgres://tickets:tickets@localhost:5433/tickets` | PostgreSQL connection string |
| `POOL_SIZE` | `20` | fixed number of database connections, identical for all strategies |

Stop the server with Ctrl+C; it finishes running requests before exiting.

### Endpoints

| Method | Path | Purpose |
|--------|------|---------|
| `POST` | `/events/{id}/ga-tickets` | buy one general-admission ticket; body `{"userId": ...}` |
| `POST` | `/seats/{id}/purchase` | buy one seat; body `{"userId": ...}` |
| `POST` | `/admin/prepare` | reset the data, create the event, seats and users, set the strategy |
| `GET` | `/admin/verify` | check the correctness invariants; `200 {"ok": ..., "violations": [...]}` |
| `GET` | `/events/{id}` | availability: remaining general-admission tickets and free seats |

Strategies: `pessimistic`, `optimistic`, `repeatable-read`, `serializable`, `atomic`.

A purchase answers `201` with `{"outcome": "SUCCESS", "attempts": 1, "ticketId": 1}`,
`409` with outcome `SOLD_OUT`, or `503` with outcome `GAVE_UP`. Ids that were not created by the
last `prepare` are rejected with `404` before any SQL runs.

```sh
curl -X POST localhost:8080/admin/prepare \
  -d '{"strategy": "atomic", "gaCapacity": 100, "seatCount": 500, "userCount": 1000}'
curl -X POST localhost:8080/seats/1/purchase -d '{"userId": 1}'
curl -X POST localhost:8080/events/1/ga-tickets -d '{"userId": 2}'
curl localhost:8080/events/1
curl localhost:8080/admin/verify
```

## Load generator

A run consists of `prepare`, then all buyers are released at the same moment and each sends one
purchase request, then `verify`. The load generator runs inside the Compose network (Windows
refuses more than a few hundred simultaneous connections from the host to a local port).

### Experiments

Every file in `scenarios/` describes one scenario: the kind of ticket, capacity or seats, hot set,
number of buyers, the strategies to compare, and the number of warm-up and measured runs.
One command performs all runs of all scenarios (6 scenarios x 5 strategies x (1 warm-up + 5 runs)
= 180 runs, a few minutes):

```sh
docker compose up -d --build --wait
docker compose run --rm loadgen -scenarios /scenarios -experiment exp1
```

The results are written to `results/exp1/`: for every measured run `<scenario>-<strategy>-r<n>.csv`
(one row per request) and `<scenario>-<strategy>-r<n>.json` (summary of the run, including the pool
size of the service). Warm-up runs are verified but their results are discarded. The exit code is 1
if `verify` failed in any run. `-scenarios` also accepts a single file, e.g. `/scenarios/seat-hot.json`.
In Git Bash, prefix the command with `MSYS_NO_PATHCONV=1`, otherwise `/scenarios` is rewritten to a
Windows path.

| Scenario | Kind | Capacity / seats | Hot set | Buyers |
|----------|------|------------------|---------|--------|
| `ga-250`, `ga-500`, `ga-1000`, `ga-2000` | general admission | 100 | - | 250 to 2000 |
| `seat-hot` | seat | 500 | 10 | 1000 |
| `seat-spread` | seat | 2000 | 2000 | 1000 |

### Analysis

Python 3 with pandas and matplotlib (`pip install -r analysis/requirements.txt`):

```sh
python analysis/analyze.py results/exp1
```

It writes to `results/exp1/analysis/`: `runs.csv` (one row per run), `summary.csv` (median, min
and max of the five runs of every scenario and strategy), `tables.tex` (results table for the
thesis) and the charts as PDF and PNG.

### Single run

```sh
docker compose up -d --build --wait
docker compose run --rm loadgen -strategy pessimistic -kind seat -seats 500 -hot 10 -buyers 1000
docker compose run --rm loadgen -strategy optimistic -kind ga -capacity 100 -buyers 500
```

| Flag | Default | Meaning |
|------|---------|---------|
| `-strategy` | `atomic` | strategy of the run |
| `-kind` | `seat` | `ga` (general admission) or `seat` |
| `-capacity` | `100` | general-admission capacity |
| `-seats` | `500` | number of seats |
| `-hot` | all seats | buyers choose their seat among the first `-hot` seats |
| `-buyers` | `1000` | number of buyers, each sends one request |
| `-seed` | `1` | seed of the seat choice; the same seed gives every strategy the same choice |
| `-scenario`, `-run` | `adhoc`, generated | names written to the results |

It prints a summary (outcomes, attempts, latency percentiles, throughput, verify) and writes
`results/<run>.csv` (one row per request) and `results/<run>.json` (summary); it exits with code 1
if `verify` fails. Before the
release it opens one connection per buyer, so that connection setup is not part of the measured
response times (the summary reports how many requests still had to open one).

## Tests

Unit tests run without a database. Integration tests need the Compose database and are
skipped unless `TEST_DATABASE_URL` is set. They truncate all tables, so they refuse to run
against a database whose name does not end in `_test`, and they hold an advisory lock so that
tests of different packages never use the database at the same time.

```sh
# bash
TEST_DATABASE_URL=postgres://tickets:tickets@localhost:5433/tickets_test go test ./...
```

```powershell
# PowerShell
$env:TEST_DATABASE_URL = 'postgres://tickets:tickets@localhost:5433/tickets_test'
go test ./...
```

The race detector needs cgo (a C compiler). Without one on the host, run the tests in a Go
container on the Compose network:

```sh
docker run --rm --network event-ticket-reservation_default -v "$PWD:/src" -w /src   -e TEST_DATABASE_URL=postgres://tickets:tickets@db:5432/tickets_test   golang:1.27 go test -race -count=20 ./internal/strategy/
```

`internal/strategy/strategy_test.go` is the concurrency harness: it releases 200 buyers at once
against every strategy and checks the answers and the invariants. It also runs a naive
read-then-write strategy (test code only) and requires the harness to detect its lost updates.

## Repository layout

```
cmd/server/          ticket service (entry point)
cmd/loadgen/         load generator (entry point)
internal/http/       HTTP handlers: purchase, availability, admin
internal/strategy/   one file per strategy, retry policy
internal/db/         connection pool, reset and seed of test data
migrations/          database schema
scenarios/           scenario files for the experiments
analysis/            Python scripts for statistics and charts
docker-compose.yml   PostgreSQL and the ticket service
Dockerfile           images of the ticket service and the load generator
```
