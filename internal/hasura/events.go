package hasura

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

const (
	outboxTriggerName = "outbox_event_created"
	outboxTableSchema = "platform"
	outboxTableName   = "outbox_events"
	eventSecretHeader = "X-Hasura-Event-Secret"
)

// eventEnvelope is the payload Hasura posts to an Event Trigger handler.
type eventEnvelope struct {
	ID      string `json:"id"`
	Trigger struct {
		Name string `json:"name"`
	} `json:"trigger"`
	Table struct {
		Schema string `json:"schema"`
		Name   string `json:"name"`
	} `json:"table"`
	Event struct {
		Op   string `json:"op"`
		Data struct {
			Old map[string]any `json:"old"`
			New map[string]any `json:"new"`
		} `json:"data"`
	} `json:"event"`
}

// event handles Hasura Event Trigger deliveries. Every delivery carries the
// X-Hasura-Event-Secret header configured in the metadata; requests without
// the shared secret are rejected before touching the body.
//
// The outbox_event_created trigger fires on every INSERT into
// platform.outbox_events and records an idempotent delivery receipt in
// platform.event_trigger_deliveries. Hasura retries non-2xx responses, so a
// transient database error results in a redelivery and the unique constraint
// makes redelivery safe.
func (h *Handler) event(c *gin.Context) {
	if !h.secretMatches(c.GetHeader(eventSecretHeader), h.cfg.EventSecret) {
		writeJSON(c, http.StatusUnauthorized, gin.H{"message": "event trigger secret missing or invalid"})
		return
	}
	var env eventEnvelope
	if err := decodeLimitedJSON(c, maxWebhookBodyBytes, &env); err != nil {
		writeJSON(c, http.StatusBadRequest, gin.H{"message": "invalid event payload"})
		return
	}
	if env.ID == "" {
		writeJSON(c, http.StatusBadRequest, gin.H{"message": "event id is required"})
		return
	}
	if env.Trigger.Name != outboxTriggerName || env.Table.Schema != outboxTableSchema || env.Table.Name != outboxTableName {
		writeJSON(c, http.StatusBadRequest, gin.H{"message": "unexpected event trigger"})
		return
	}
	if strings.ToUpper(env.Event.Op) != "INSERT" {
		writeJSON(c, http.StatusBadRequest, gin.H{"message": "unexpected event operation"})
		return
	}
	row := env.Event.Data.New
	aggregateType := stringField(row, "aggregate_type")
	aggregateID := stringField(row, "aggregate_id")
	eventType := stringField(row, "event_type")
	eventUUID := stringField(row, "event_id")
	if eventUUID == "" || aggregateType == "" || eventType == "" {
		writeJSON(c, http.StatusBadRequest, gin.H{"message": "outbox event payload is incomplete"})
		return
	}
	payload, err := json.Marshal(row)
	if err != nil {
		writeJSON(c, http.StatusBadRequest, gin.H{"message": "outbox event payload is not serialisable"})
		return
	}
	var deliveryID int64
	err = h.db.QueryRow(c.Request.Context(), `
		INSERT INTO platform.event_trigger_deliveries (event_id, trigger_name, table_schema, table_name, operation, aggregate_type, aggregate_id, event_type, payload)
		VALUES ($1::uuid, $2, $3, $4, $5, $6, $7, $8, $9::jsonb)
		ON CONFLICT (trigger_name, event_id) DO UPDATE SET payload = EXCLUDED.payload
		RETURNING id`, eventUUID, outboxTriggerName, outboxTableSchema, outboxTableName, "INSERT", aggregateType, aggregateID, eventType, string(payload)).Scan(&deliveryID)
	if err != nil {
		h.log.Error().Err(err).Str("event_id", env.ID).Msg("hasura event trigger delivery could not be recorded")
		writeJSON(c, http.StatusInternalServerError, gin.H{"message": "delivery could not be recorded"})
		return
	}
	h.log.Info().
		Str("trigger", outboxTriggerName).
		Str("event_id", eventUUID).
		Str("aggregate_type", aggregateType).
		Str("aggregate_id", aggregateID).
		Str("event_type", eventType).
		Int64("delivery_id", deliveryID).
		Msg("hasura event trigger delivered")
	writeJSON(c, http.StatusOK, gin.H{"deliveryId": deliveryID, "eventId": eventUUID})
}
