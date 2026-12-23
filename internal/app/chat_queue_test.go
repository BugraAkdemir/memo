package app

import (
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"memo/internal/whatsapp"
)

const ownJID = "905550000037@s.whatsapp.net"

// While a reply to somebody is being prepared (up to minutes), "#cancel 12" has
// to be handled at once: it used to wait in line until the reply was sent.
func TestOwnerCommandsDoNotWaitBehindOtherMessages(t *testing.T) {
	release := make(chan struct{})
	started := make(chan struct{}, 10)
	queue := newChatQueue(1, 100, goRecover)
	other := func(whatsapp.Message) { started <- struct{}{}; <-release }
	var owner []string
	own := func(m whatsapp.Message) { owner = append(owner, m.Text) }
	for i := range 5 {
		routeWhatsAppMessage(queue, whatsapp.Message{ChatJID: fmt.Sprintf("90555%d@s.whatsapp.net", i), Text: "question"}, []string{ownJID}, own, other)
	}
	<-started // one is being prepared, the others wait
	routeWhatsAppMessage(queue, whatsapp.Message{ChatJID: ownJID, FromMe: true, Text: "#cancel 12"}, []string{ownJID}, own, other)
	// Not a command of the owner: somebody else cannot write into this chat.
	routeWhatsAppMessage(queue, whatsapp.Message{ChatJID: ownJID, Text: "#approve 12"}, []string{ownJID}, own, other)
	if !slices.Equal(owner, []string{"#cancel 12"}) {
		t.Fatalf("handled at once: %v", owner)
	}
	// A panic in one message does not end the loop.
	routeWhatsAppMessage(queue, whatsapp.Message{ChatJID: ownJID, FromMe: true, Text: "x"}, []string{ownJID}, func(whatsapp.Message) { panic("test") }, other)
	close(release)
}

func TestChatQueueKeepsTheOrderWithinAChat(t *testing.T) {
	var mu sync.Mutex
	got := map[string][]int{}
	var wg sync.WaitGroup
	queue := newChatQueue(3, 1000, goRecover)
	for i := range 60 {
		chat := fmt.Sprint(i % 4)
		wg.Add(1)
		if !queue.add(chat, func() {
			defer wg.Done()
			time.Sleep(time.Duration(i%3) * time.Millisecond)
			mu.Lock()
			got[chat] = append(got[chat], i)
			mu.Unlock()
			if i == 10 {
				panic("test: the chat goes on")
			}
		}) {
			t.Fatal("refused")
		}
	}
	wg.Wait()
	for chat, order := range got {
		if len(order) != 15 || !slices.IsSorted(order) {
			t.Errorf("chat %s ran as %v", chat, order)
		}
	}
}

func TestChatQueueIsBounded(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	queue := newChatQueue(1, 3, goRecover)
	for i := range 3 {
		if !queue.add("a", func() { <-release }) {
			t.Fatalf("job %d refused", i)
		}
	}
	if queue.add("b", func() {}) {
		t.Fatal("accepted more than the limit")
	}
}
