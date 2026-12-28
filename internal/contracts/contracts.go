// Package contracts mirrors packages/contracts/v1 in Go (P01-03, BE-03).
package contracts

import (
	"encoding/json"
	"fmt"
)

const (
	SupportedSchemaVersion = 1
	MaxControlMessageBytes = 64 * 1024
)

type Envelope struct {
	SchemaVersion    int             `json:"schemaVersion"`
	RequestID        string          `json:"requestId"`
	Command          string          `json:"command"`
	ExpectedRevision *int64          `json:"expectedRevision,omitempty"`
	IdempotencyKey   string          `json:"idempotencyKey,omitempty"`
	Payload          json.RawMessage `json:"payload"`
}

type StreamEvent struct {
	SchemaVersion int             `json:"schemaVersion"`
	StreamID      string          `json:"streamId"`
	Sequence      int64           `json:"sequence"`
	Revision      int64           `json:"revision"`
	Generation    int64           `json:"generation"`
	Event         string          `json:"event"`
	OperationID   *string         `json:"operationId,omitempty"`
	Data          json.RawMessage `json:"data"`
}

type ApiError struct {
	SchemaVersion int            `json:"schemaVersion"`
	ReasonCode    string         `json:"reasonCode"`
	SafeParams    map[string]any `json:"safeParams,omitempty"`
	Retryable     bool           `json:"retryable"`
	NextAction    *string        `json:"nextAction,omitempty"`
}

// ResponseFrame answers one request. Exactly one of Result or Error is set.
type ResponseFrame struct {
	SchemaVersion int             `json:"schemaVersion"`
	RequestID     string          `json:"requestId"`
	OK            bool            `json:"ok"`
	Revision      int64           `json:"revision"`
	Result        json.RawMessage `json:"result,omitempty"`
	Error         *ApiError       `json:"error,omitempty"`
}

// DecodeEnvelope enforces size and major schema version limits (E01-01).
func DecodeEnvelope(raw []byte) (Envelope, error) {
	var e Envelope
	if len(raw) > MaxControlMessageBytes {
		return e, fmt.Errorf("INVALID_REQUEST: payload exceeds %d bytes", MaxControlMessageBytes)
	}
	if err := json.Unmarshal(raw, &e); err != nil {
		return e, fmt.Errorf("INVALID_REQUEST: %w", err)
	}
	if e.SchemaVersion != SupportedSchemaVersion {
		return e, fmt.Errorf("SCHEMA_UNSUPPORTED: unsupported schemaVersion %d", e.SchemaVersion)
	}
	if e.RequestID == "" || e.Command == "" {
		return e, fmt.Errorf("INVALID_REQUEST: missing requestId or command")
	}
	return e, nil
}
