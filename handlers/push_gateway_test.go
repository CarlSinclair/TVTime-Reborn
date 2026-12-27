package handlers_test

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// A phone registers with the gateway, a message is left for it and the phone
// collects it, all without an account or a CSRF token.
func TestPushGatewaySignedOut(t *testing.T) {
	e := newEnv(t)
	resp, err := http.Post(e.srv.URL+"/push/gw/devices", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var dev struct{ ID, Token, Endpoint string }
	if err := json.NewDecoder(resp.Body).Decode(&dev); err != nil || resp.StatusCode != http.StatusCreated {
		t.Fatalf("register: %d %v", resp.StatusCode, err)
	}
	at, err := url.Parse(dev.Endpoint)
	if err != nil || !strings.HasPrefix(at.Path, "/push/gw/m/") {
		t.Fatalf("endpoint %q: %v", dev.Endpoint, err)
	}
	req, _ := http.NewRequest(http.MethodPost, e.srv.URL+at.Path, strings.NewReader(strings.Repeat("sealed", 10)))
	req.Header.Set("Content-Encoding", "aes128gcm")
	req.Header.Set("TTL", "60")
	left, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	left.Body.Close()
	if left.StatusCode != http.StatusCreated {
		t.Errorf("leaving a message: %d", left.StatusCode)
	}
	pull, err := http.Get(e.srv.URL + "/push/gw/pull")
	if err != nil {
		t.Fatal(err)
	}
	pull.Body.Close()
	if pull.StatusCode != http.StatusUnauthorized {
		t.Errorf("collecting without a token: %d", pull.StatusCode)
	}
}
