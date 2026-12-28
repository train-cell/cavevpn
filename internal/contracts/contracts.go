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

type Checks struct {
	Tunnel   string `json:"tunnel"`
	DNS      string `json:"dns"`
	EgressV4 string `json:"egressV4"`
	EgressV6 string `json:"egressV6"`
	Block    string `json:"block"`
}

type Snapshot struct {
	SchemaVersion   int     `json:"schemaVersion"`
	Revision        int64   `json:"revision"`
	Generation      int64   `json:"generation"`
	State           string  `json:"state"`
	Desired         string  `json:"desired,omitempty"`
	ActiveExitID    *string `json:"activeExitId"`
	RequestedExitID *string `json:"requestedExitId"`
	Checks          Checks  `json:"checks"`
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

// DecodeEnvelope enforces size and major schema version limits (E01-01).
func DecodeEnvelope(raw []byte) (Envelope, error) {
	var e Envelope
	if len(raw) > MaxControlMessageBytes {
		return e, fmt.Errorf("PROFILE_UNSUPPORTED: payload exceeds %d bytes", MaxControlMessageBytes)
	}
	if err := json.Unmarshal(raw, &e); err != nil {
		return e, fmt.Errorf("PROFILE_UNSUPPORTED: %w", err)
	}
	if e.SchemaVersion != SupportedSchemaVersion {
		return e, fmt.Errorf("UPDATE_REJECTED: unsupported schemaVersion %d", e.SchemaVersion)
	}
	if e.RequestID == "" || e.Command == "" {
		return e, fmt.Errorf("PROFILE_UNSUPPORTED: missing requestId or command")
	}
	return e, nil
}
