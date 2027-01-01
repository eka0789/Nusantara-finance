-- ============================================================================
-- 000009_hasura_bridge.up.sql
-- Durable receipts for Hasura Event Trigger deliveries. The GraphQL layer
-- never owns business state: every write arrives through a Go Action and
-- every event delivery is acknowledged into this ledger so Hasura's retry
-- mechanism is idempotent and operators can audit fan-out.
-- ============================================================================

CREATE TABLE platform.event_trigger_deliveries (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    event_id uuid NOT NULL,
    trigger_name text NOT NULL CHECK (length(btrim(trigger_name)) BETWEEN 1 AND 120),
    table_schema text NOT NULL,
    table_name text NOT NULL,
    operation text NOT NULL CHECK (operation IN ('INSERT', 'UPDATE', 'DELETE', 'MANUAL')),
    aggregate_type text NOT NULL DEFAULT '',
    aggregate_id text NOT NULL DEFAULT '',
    event_type text NOT NULL DEFAULT '',
    payload jsonb NOT NULL DEFAULT '{}'::jsonb,
    received_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (trigger_name, event_id)
);

CREATE INDEX event_trigger_deliveries_received_idx ON platform.event_trigger_deliveries (received_at DESC);
CREATE INDEX event_trigger_deliveries_aggregate_idx ON platform.event_trigger_deliveries (aggregate_type, aggregate_id, received_at DESC);

-- Event Trigger receipts are written by the Go bridge only; the Hasura role
-- gets read access through metadata permissions, never direct INSERT.
REVOKE INSERT, UPDATE, DELETE, TRUNCATE ON platform.event_trigger_deliveries FROM PUBLIC;
