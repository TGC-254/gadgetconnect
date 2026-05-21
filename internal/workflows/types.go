package workflows

import (
	"context"
	"time"

	"gadgetconnect/internal/attio"
)

type SegmentChangedEvent struct {
	EventType  string
	RecordID   string
	ObjectSlug string
	Customer   attio.Customer
	OldSegment string
	NewSegment string
	Raw        map[string]interface{}
}

type InboundMessage struct {
	From             string
	To               string
	Body             string
	MessageSID       string
	ProfileName      string
	WaID             string
	NumMedia         int
	MediaURL         string
	MediaContentType string
}

type StatusCallback struct {
	MessageSID    string
	MessageStatus string
	To            string
	From          string
	ErrorCode     string
	ErrorMessage  string
}

type Result struct {
	Status      string `json:"status"`
	Skipped     bool   `json:"skipped,omitempty"`
	Reason      string `json:"reason,omitempty"`
	WorkflowKey string `json:"workflow_key,omitempty"`
	MessageSID  string `json:"message_sid,omitempty"`
	Intent      string `json:"intent,omitempty"`
	Category    string `json:"category,omitempty"`
}

type Logger interface {
	Printf(format string, args ...interface{})
}

type lastSentUpdater interface {
	UpdateLastWhatsAppSent(ctx context.Context, recordID string, sentAt time.Time) error
}
