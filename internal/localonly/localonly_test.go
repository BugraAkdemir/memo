package localonly

import (
	"errors"
	"fmt"
	"testing"
)

func TestIsHere(t *testing.T) {
	for _, address := range []string{
		"http://127.0.0.1:8081/v1", "http://localhost:11434/v1", "HTTP://LOCALHOST/", "http://[::1]:1/v1",
		"http://127.1.2.3", "http://0.0.0.0:8080", "http://host.docker.internal:11434",
	} {
		if !IsHere(address) {
			t.Errorf("%s is on this computer", address)
		}
	}
	for _, address := range []string{
		"", "https://api.openai.com/v1", "http://192.168.1.20:11434/v1", "http://localhost.example.com",
		"http://127.0.0.1.example.com", "http://example.com/?x=localhost", "http://localhost@example.com/", "127.0.0.1", "::bad",
	} {
		if IsHere(address) {
			t.Errorf("%q is not on this computer", address)
		}
	}
}

func TestCheck_OnlyWhileTheSwitchIsOn(t *testing.T) {
	t.Cleanup(func() { Set(false) })
	Set(false)
	if err := Check("Acme", "https://acme.example"); err != nil {
		t.Errorf("switch off: %v", err)
	}
	Set(true)
	if err := Check("here", "http://127.0.0.1:1"); err != nil {
		t.Errorf("this computer: %v", err)
	}
	err := Check(`My "own" Acme`, "")
	var blocked *Error
	if !errors.As(err, &blocked) {
		t.Fatalf("a service without an address passed: %v", err)
	}
	to, ok := Blocked(fmt.Sprintf("all providers failed: %v (retried 2 times)", err))
	if !ok || to != `My "own" Acme` {
		t.Errorf("Blocked = %q, %v", to, ok)
	}
	if _, ok := Blocked("status 401"); ok {
		t.Error("another failure was taken for this one")
	}
}
