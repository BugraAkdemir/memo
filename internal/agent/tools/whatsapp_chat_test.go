package tools

import "testing"

// A partial name may match somebody else, so the person approving a message
// has to see the chat it really goes to.
func TestFindWhatsAppChat(t *testing.T) {
	withFakeWhatsAppClient(t, &fakeWhatsAppClient{chats: []WhatsAppChat{
		{JID: "905550000001@s.whatsapp.net", DisplayName: "Alina Kaya"},
		{JID: "905550000002@s.whatsapp.net", DisplayName: "905550000002"},
	}})
	jid, name, err := FindWhatsAppChat("Ali")
	if err != nil || jid != "905550000001@s.whatsapp.net" || name != "Alina Kaya" {
		t.Fatalf("partial name = %q, %q, %v", jid, name, err)
	}
	if jid, name, err = FindWhatsAppChat("905550000002@s.whatsapp.net"); err != nil || jid != "905550000002@s.whatsapp.net" || name != "" {
		t.Fatalf("chat without a name = %q, %q, %v", jid, name, err)
	}
	if _, _, err = FindWhatsAppChat("Nobody"); err == nil {
		t.Fatal("an unknown name was accepted")
	}
	WhatsAppClient = nil
	if _, _, err = FindWhatsAppChat("Ali"); err == nil {
		t.Fatal("no error without WhatsApp")
	}
}
