package whatsapp

import (
	"slices"
	"testing"
	"time"

	waEvent "go.mau.fi/whatsmeow/types/events"
)

// WhatsApp sends six codes at once, valid one after another. Memo used to show
// the first one forever, so a scan after the first minute always failed.
func TestValidQRCodesFollowTheirLifetime(t *testing.T) {
	codes := []string{"a", "b", "c"}
	for _, tc := range []struct {
		age  time.Duration
		want []string
	}{
		{0, []string{"a", "b", "c"}},
		{59 * time.Second, []string{"a", "b", "c"}},
		{60 * time.Second, []string{"b", "c"}},
		{79 * time.Second, []string{"b", "c"}},
		{80 * time.Second, []string{"c"}},
		{100 * time.Second, []string{}},
		{time.Hour, []string{}},
	} {
		if got := validQRCodes(codes, tc.age); !slices.Equal(got, tc.want) {
			t.Errorf("after %v: %v, want %v", tc.age, got, tc.want)
		}
	}
	if got := validQRCodes(nil, 0); len(got) != 0 {
		t.Errorf("no codes: %v", got)
	}
}

func TestQRCodesDropsAnExpiredBatch(t *testing.T) {
	c := NewClient(Config{})
	c.handleEvent(&waEvent.QR{Codes: []string{"a", "b"}})
	if got := c.QRCodes(); len(got) != 2 || got[0] != "a" {
		t.Fatalf("fresh batch = %v", got)
	}
	c.startMu.Lock()
	c.qrAt = time.Now().Add(-61 * time.Second)
	c.startMu.Unlock()
	if got := c.QRCodes(); len(got) != 1 || got[0] != "b" {
		t.Fatalf("after a minute = %v", got)
	}
	c.startMu.Lock()
	c.qrAt = time.Now().Add(-2 * time.Minute)
	c.startMu.Unlock()
	if got := c.QRCodes(); len(got) != 0 {
		t.Fatalf("used up batch = %v", got)
	}
}
