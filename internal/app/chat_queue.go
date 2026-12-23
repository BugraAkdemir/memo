package app

import "sync"

// chatQueue runs slow work for incoming messages next to the loop that receives
// them: in order within one chat, a few chats at a time, and never more than a
// bounded number waiting. The loop itself stays free for what the owner writes,
// above all for "#cancel 12" while a reply is counting down.
type chatQueue struct {
	mu      sync.Mutex
	waiting map[string][]func() // a present key means that a goroutine runs this chat
	n       int
	max     int
	slots   chan struct{}
	start   func(label string, fn func())
}

func newChatQueue(parallel, max int, start func(label string, fn func())) *chatQueue {
	return &chatQueue{waiting: map[string][]func(){}, max: max, slots: make(chan struct{}, parallel), start: start}
}

// add queues job for chat and reports false when too much is waiting already.
func (q *chatQueue) add(chat string, job func()) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.n >= q.max {
		return false
	}
	q.n++
	jobs, running := q.waiting[chat]
	q.waiting[chat] = append(jobs, job)
	if !running {
		q.start("chatQueue", func() { q.run(chat) })
	}
	return true
}

func (q *chatQueue) run(chat string) {
	for {
		q.mu.Lock()
		jobs := q.waiting[chat]
		if len(jobs) == 0 {
			delete(q.waiting, chat)
			q.mu.Unlock()
			return
		}
		q.waiting[chat] = jobs[1:]
		q.mu.Unlock()

		q.slots <- struct{}{}
		func() {
			defer func() {
				<-q.slots
				q.mu.Lock()
				q.n--
				q.mu.Unlock()
			}()
			defer recoverPanic("chatQueue job")
			jobs[0]()
		}()
	}
}
