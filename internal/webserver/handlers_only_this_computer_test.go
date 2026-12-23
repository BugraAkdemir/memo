package webserver

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type onlyHereStub struct {
	*swarmStubBridge
	on       bool
	failWith error
}

func (b *onlyHereStub) GetOnlyThisComputer() bool { return b.on }
func (b *onlyHereStub) SetOnlyThisComputer(on bool) error {
	if b.failWith == nil {
		b.on = on
	}
	return b.failWith
}
func (b *onlyHereStub) LocalModelOnThisComputer() bool { return true }

func TestOnlyThisComputerEndpoint(t *testing.T) {
	stub := &onlyHereStub{swarmStubBridge: &swarmStubBridge{}}
	s := New(stub)
	s.fullBridge = stub
	call := func(method, body string) (int, string) {
		w := httptest.NewRecorder()
		s.handleOnlyThisComputer(w, httptest.NewRequest(method, "/api/privacy/only-this-computer", strings.NewReader(body)))
		return w.Code, w.Body.String()
	}

	if code, body := call("GET", ""); code != http.StatusOK || !strings.Contains(body, `"enabled":false`) || !strings.Contains(body, `"local_model_on_this_computer":true`) {
		t.Errorf("GET = %d %s", code, body)
	}
	if code, body := call("PUT", `{"enabled":true}`); code != http.StatusOK || !strings.Contains(body, `"enabled":true`) || !stub.on {
		t.Errorf("PUT = %d %s, on = %v", code, body, stub.on)
	}
	for _, body := range []string{"", "{}", `{"enabled":"no"}`} {
		if code, _ := call("PUT", body); code != http.StatusBadRequest || !stub.on {
			t.Errorf("PUT %q = %d, on = %v; a broken request must not turn it off", body, code, stub.on)
		}
	}
	if code, _ := call("DELETE", ""); code != http.StatusMethodNotAllowed {
		t.Errorf("DELETE = %d", code)
	}
	stub.failWith = errors.New("disk full")
	if code, _ := call("PUT", `{"enabled":false}`); code != http.StatusInternalServerError {
		t.Errorf("failed save = %d", code)
	}
}
