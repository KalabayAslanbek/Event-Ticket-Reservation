-- Schema of the ticket service (thesis Section 3.3, Table 3.2).
--
-- Deliberately missing:
--   * CHECK (ga_sold <= ga_capacity) and UNIQUE (tickets.seat_id): correctness must come
--     only from the concurrency strategy under test and is checked by /admin/verify.
--   * Foreign keys: their checks lock the referenced rows (FOR KEY SHARE), and every
--     ticket references the same events row, which would add hidden contention.
--
-- ga_sold and seats.status duplicate information that could be derived from tickets,
-- so that every purchase modifies exactly one existing row.

CREATE TYPE seat_status AS ENUM ('FREE', 'SOLD');

CREATE TABLE events (
    id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name        text    NOT NULL,
    ga_capacity integer NOT NULL,
    ga_sold     integer NOT NULL DEFAULT 0,
    version     integer NOT NULL DEFAULT 1  -- used only by the optimistic strategy
);

CREATE TABLE seats (
    id       bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    event_id bigint      NOT NULL,
    label    text        NOT NULL,
    status   seat_status NOT NULL DEFAULT 'FREE',
    version  integer     NOT NULL DEFAULT 1  -- used only by the optimistic strategy
);

CREATE TABLE users (
    id   bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name text NOT NULL
);

CREATE TABLE tickets (
    id           bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    event_id     bigint      NOT NULL,
    user_id      bigint      NOT NULL,
    seat_id      bigint,     -- NULL for general admission
    purchased_at timestamptz NOT NULL
);

CREATE INDEX seats_event_id_idx   ON seats (event_id);
CREATE INDEX tickets_event_id_idx ON tickets (event_id);
