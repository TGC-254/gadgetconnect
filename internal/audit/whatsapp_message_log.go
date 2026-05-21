package audit

import (
	"context"
	"sync"
	"time"

	"gadgetconnect/internal/state"
)

type WhatsAppMessageLog = state.WhatsAppMessageLog

type MessageStore interface {
	Record(ctx context.Context, msg WhatsAppMessageLog) (int64, error)
	UpdateStatus(ctx context.Context, messageSID, status, errorMessage string, deliveredAt, readAt *time.Time) error
	FindBySID(ctx context.Context, messageSID string) (*WhatsAppMessageLog, error)
	LastOutboundSentAt(ctx context.Context, phone string, workflowKeys []string) (time.Time, error)
}

type StateMessageStore struct {
	store state.StateStore
}

func NewStateMessageStore(store state.StateStore) *StateMessageStore {
	return &StateMessageStore{store: store}
}

func (s *StateMessageStore) Record(ctx context.Context, msg WhatsAppMessageLog) (int64, error) {
	if s == nil || s.store == nil {
		return 0, nil
	}
	return s.store.RecordWhatsAppMessageLog(msg)
}

func (s *StateMessageStore) UpdateStatus(ctx context.Context, messageSID, status, errorMessage string, deliveredAt, readAt *time.Time) error {
	if s == nil || s.store == nil {
		return nil
	}
	return s.store.UpdateWhatsAppMessageStatus(messageSID, status, errorMessage, deliveredAt, readAt)
}

func (s *StateMessageStore) FindBySID(ctx context.Context, messageSID string) (*WhatsAppMessageLog, error) {
	if s == nil || s.store == nil {
		return nil, nil
	}
	return s.store.FindWhatsAppMessageBySID(messageSID)
}

func (s *StateMessageStore) LastOutboundSentAt(ctx context.Context, phone string, workflowKeys []string) (time.Time, error) {
	if s == nil || s.store == nil {
		return time.Time{}, nil
	}
	return s.store.LastOutboundWhatsAppSentAt(phone, workflowKeys)
}

type MemoryMessageStore struct {
	mu     sync.Mutex
	nextID int64
	items  []WhatsAppMessageLog
	now    func() time.Time
}

func NewMemoryMessageStore() *MemoryMessageStore {
	return &MemoryMessageStore{now: time.Now}
}

func (s *MemoryMessageStore) Record(ctx context.Context, msg WhatsAppMessageLog) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.nextID++
	now := s.now()
	msg.ID = s.nextID
	if msg.CreatedAt.IsZero() {
		msg.CreatedAt = now
	}
	if msg.UpdatedAt.IsZero() {
		msg.UpdatedAt = msg.CreatedAt
	}
	s.items = append(s.items, msg)
	return msg.ID, nil
}

func (s *MemoryMessageStore) UpdateStatus(ctx context.Context, messageSID, status, errorMessage string, deliveredAt, readAt *time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	for i := range s.items {
		if s.items[i].TwilioMessageSID == messageSID || s.items[i].MessageID == messageSID {
			s.items[i].Status = status
			s.items[i].ErrorMessage = errorMessage
			s.items[i].UpdatedAt = s.now()
			if deliveredAt != nil {
				s.items[i].DeliveredAt = *deliveredAt
			}
			if readAt != nil {
				s.items[i].ReadAt = *readAt
			}
			return nil
		}
	}
	return nil
}

func (s *MemoryMessageStore) FindBySID(ctx context.Context, messageSID string) (*WhatsAppMessageLog, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	for i := range s.items {
		if s.items[i].TwilioMessageSID == messageSID || s.items[i].MessageID == messageSID {
			item := s.items[i]
			return &item, nil
		}
	}
	return nil, nil
}

func (s *MemoryMessageStore) LastOutboundSentAt(ctx context.Context, phone string, workflowKeys []string) (time.Time, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	allowed := make(map[string]struct{}, len(workflowKeys))
	for _, key := range workflowKeys {
		allowed[key] = struct{}{}
	}

	var latest time.Time
	for _, item := range s.items {
		if item.Phone != phone || item.Direction != "outbound" {
			continue
		}
		if len(allowed) > 0 {
			if _, ok := allowed[item.WorkflowKey]; !ok {
				continue
			}
		}
		if item.CreatedAt.After(latest) {
			latest = item.CreatedAt
		}
	}
	return latest, nil
}

func (s *MemoryMessageStore) Items() []WhatsAppMessageLog {
	s.mu.Lock()
	defer s.mu.Unlock()

	items := make([]WhatsAppMessageLog, len(s.items))
	copy(items, s.items)
	return items
}
