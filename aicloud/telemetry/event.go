// Copyright 2026 Sneat.app

// Package telemetry defines bounded, content-free analytical events. The
// transport is injected by the application host.
package telemetry

import (
	"context"
	"time"
)

// Event is the BigQuery table-schema payload published to Pub/Sub.
// EventID is the deduplication key for at-least-once delivery.
type Event struct {
	EventID        string    `json:"event_id"`
	InteractionID  string    `json:"interaction_id"`
	EventType      string    `json:"event_type"`
	OccurredAt     time.Time `json:"occurred_at"`
	UserID         string    `json:"user_id"`
	Product        string    `json:"product"`
	Feature        string    `json:"feature,omitempty"`
	InstallationID string    `json:"installation_id,omitempty"`
	SessionID      string    `json:"session_id,omitempty"`
	ConversationID string    `json:"conversation_id,omitempty"`
	ClientType     string    `json:"client_type,omitempty"`
	ClientName     string    `json:"client_name,omitempty"`
	ClientVersion  string    `json:"client_version,omitempty"`
	OS             string    `json:"os,omitempty"`
	Arch           string    `json:"arch,omitempty"`
	Locale         string    `json:"locale,omitempty"`
	// Payload is serialized JSON text: Pub/Sub's use_table_schema mode
	// requires a JSON BigQuery column to receive an escaped JSON string.
	Payload string `json:"payload"`
}

// Sink is implemented by a durable publisher in the host or a fake in tests.
type Sink interface {
	Publish(context.Context, Event) error
}
