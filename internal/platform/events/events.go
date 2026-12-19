package events

import (
	"encoding/json"
	"time"

	"github.com/google/uuid"
)

const (
	SubjectDepositCompleted  = "wallet.events.deposit.completed.v1"
	SubjectTransferCompleted = "transfer.events.completed.v1"
	SubjectTransferFailed    = "transfer.events.failed.v1"
)

// Envelope is the canonical event schema published to outbox & NATS JetStream.
type Envelope struct {
	ID           uuid.UUID         `json:"id"`
	Type         string            `json:"type"`
	AggregateID  uuid.UUID         `json:"aggregate_id"`
	OccurredAt   time.Time         `json:"occurred_at"`
	TraceContext map[string]string `json:"trace_context,omitempty"`
	Data         json.RawMessage   `json:"data"`
}

type DepositCompletedData struct {
	TransactionID uuid.UUID `json:"transaction_id"`
	WalletID      uuid.UUID `json:"wallet_id"`
	UserID        uuid.UUID `json:"user_id"`
	Amount        int64     `json:"amount"`
	Currency      string    `json:"currency"`
	ReferenceID   string    `json:"reference_id"`
	Balance       int64     `json:"balance"`
}

type TransferCompletedData struct {
	TransferID   uuid.UUID `json:"transfer_id"`
	FromUserID   uuid.UUID `json:"from_user_id"`
	ToUserID     uuid.UUID `json:"to_user_id"`
	FromWalletID uuid.UUID `json:"from_wallet_id"`
	ToWalletID   uuid.UUID `json:"to_wallet_id"`
	Amount       int64     `json:"amount"`
	Currency     string    `json:"currency"`
}

type TransferFailedData struct {
	TransferID   uuid.UUID `json:"transfer_id"`
	FromUserID   uuid.UUID `json:"from_user_id"`
	FromWalletID uuid.UUID `json:"from_wallet_id"`
	ToWalletID   uuid.UUID `json:"to_wallet_id"`
	Amount       int64     `json:"amount"`
	Currency     string    `json:"currency"`
	Reason       string    `json:"reason"`
	Reversed     bool      `json:"reversed"`
}

func NewEnvelope(eventType string, aggregateID uuid.UUID, data any) (Envelope, []byte, error) {
	id, err := uuid.NewV7()
	if err != nil {
		id = uuid.New()
	}
	raw, err := json.Marshal(data)
	if err != nil {
		return Envelope{}, nil, err
	}
	env := Envelope{
		ID:          id,
		Type:        eventType,
		AggregateID: aggregateID,
		OccurredAt:  time.Now().UTC(),
		Data:        raw,
	}
	b, err := json.Marshal(env)
	return env, b, err
}
