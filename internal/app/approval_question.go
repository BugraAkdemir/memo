package app

import (
	"context"
	"sync"
	"time"

	"memo/internal/twin"
)

// approvalAnswerTime is how long a plain "yes" can still answer a question about
// a prepared reply. After that the reply needs its number.
const approvalAnswerTime = time.Hour

// approvalQuestions remembers, per chat with the person, the reply Memo asked
// about last. A bare "evet" or "yes" is ordinary conversation, so it may decide
// about a reply only when that question is the last thing Memo said there.
// Memory only: after a restart a reply needs its number.
type approvalQuestions struct {
	mu   sync.Mutex
	last map[string]approvalQuestion
}

type approvalQuestion struct {
	id   string
	at   time.Time
	sent int // the chat's counter of sent messages right after the question
	// before is the reply asked about directly before, with nothing in between:
	// two questions in a row and one "yes" is not clear.
	before string
}

func (q *approvalQuestions) asked(target, id string, sent int) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.last == nil {
		q.last = map[string]approvalQuestion{}
	}
	now := time.Now()
	next := approvalQuestion{id: id, at: now, sent: sent}
	if prev, ok := q.last[target]; ok && prev.id != id && prev.sent == sent-1 && now.Sub(prev.at) < approvalAnswerTime {
		next.before = prev.id
	}
	q.last[target] = next
}

// approvalAnswered returns the reply that a bare "yes" or "cancel" in this chat
// is about, "" for none; clear is false when it could be about two.
func (a *App) approvalAnswered(ctx context.Context, s *twin.Store, target string) (id string, clear bool) {
	a.approvalAsked.mu.Lock()
	q, ok := a.approvalAsked.last[target]
	a.approvalAsked.mu.Unlock()
	if !ok || time.Since(q.at) > approvalAnswerTime {
		return "", false
	}
	for _, t := range a.approvalTargets() {
		if t.key != target {
			continue
		}
		if t.sent() != q.sent {
			return "", false // Memo said something else since
		}
		if q.before != "" {
			if prev, err := s.Action(ctx, q.before); err == nil && prev.State == "pending" {
				return q.id, false
			}
		}
		return q.id, true
	}
	return "", false
}
