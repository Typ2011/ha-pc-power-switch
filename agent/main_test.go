package main

import (
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

func approve(ip, code string) (bool, error) { return true, nil }

// newAgent uses only fakes: no popup and no shutdown.
func newAgent(t *testing.T, key string) (*agent, *httptest.Server) {
	t.Helper()
	keyFile := filepath.Join(t.TempDir(), "key.txt")
	if err := os.WriteFile(keyFile, []byte(key), 0o600); err != nil {
		t.Fatal(err)
	}
	a := &agent{
		port:     9770,
		keyFile:  keyFile,
		key:      key,
		shutdown: func() error { t.Error("unexpected shutdown"); return nil },
		ask:      func(ip, code string) (bool, error) { t.Error("unexpected popup"); return false, nil },
	}
	server := httptest.NewServer(a.handler())
	t.Cleanup(server.Close)
	return a, server
}

func send(t *testing.T, method, url, auth, contentType, body string) (int, map[string]any) {
	t.Helper()
	req, err := http.NewRequest(method, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Error(err)
		return 0, nil
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	var answer map[string]any
	json.Unmarshal(data, &answer)
	return resp.StatusCode, answer
}

func pair(t *testing.T, server *httptest.Server) (int, string) {
	t.Helper()
	code, answer := send(t, "POST", server.URL+"/pair", "", "application/json", `{"code":"1234"}`)
	key, _ := answer["key"].(string)
	return code, key
}

func getStatus(t *testing.T, server *httptest.Server, key string) int {
	t.Helper()
	code, _ := send(t, "GET", server.URL+"/status", "Bearer "+key, "", "")
	return code
}

func expect(t *testing.T, what string, got, want any) {
	t.Helper()
	if got != want {
		t.Errorf("%s: got %v, want %v", what, got, want)
	}
}

func savedKey(t *testing.T, a *agent) string {
	t.Helper()
	data, err := os.ReadFile(a.keyFile)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestHandler(t *testing.T) {
	const good = "Bearer secret"
	tests := []struct {
		name, method, path, auth string
		shutdownErr              error
		wantCode, wantCalls      int
	}{
		{"status ok", "GET", "/status", good, nil, 200, 0},
		{"status no auth", "GET", "/status", "", nil, 401, 0},
		{"status wrong key", "GET", "/status", "Bearer secreT", nil, 401, 0},
		{"status key without scheme", "GET", "/status", "secret", nil, 401, 0},
		{"status POST", "POST", "/status", good, nil, 405, 0},
		{"status HEAD", "HEAD", "/status", good, nil, 405, 0},
		{"shutdown ok", "POST", "/shutdown", good, nil, 202, 1},
		{"shutdown fails", "POST", "/shutdown", good, errors.New("boom"), 500, 1},
		{"shutdown no auth", "POST", "/shutdown", "", nil, 401, 0},
		{"shutdown wrong key", "POST", "/shutdown", "Bearer wrong", nil, 401, 0},
		{"shutdown GET", "GET", "/shutdown", good, nil, 405, 0},
		{"pair GET", "GET", "/pair", "", nil, 405, 0},
		{"unpair no auth", "POST", "/unpair", "", nil, 401, 0},
		{"unpair GET", "GET", "/unpair", good, nil, 405, 0},
		{"unknown path", "GET", "/", good, nil, 404, 0},
		{"unknown path POST", "POST", "/shutdown/x", good, nil, 404, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a, server := newAgent(t, "secret")
			calls := 0
			a.shutdown = func() error {
				calls++
				return tt.shutdownErr
			}
			code, _ := send(t, tt.method, server.URL+tt.path, tt.auth, "", "")
			expect(t, "code", code, tt.wantCode)
			expect(t, "shutdown calls", calls, tt.wantCalls)
			expect(t, "key file", savedKey(t, a), "secret")
		})
	}
}

func checkIdentity(t *testing.T, answer map[string]any, fields int) {
	t.Helper()
	hostname, _ := os.Hostname()
	expect(t, "fields", len(answer), fields)
	expect(t, "app", answer["app"], "windows_pc_power_switch")
	expect(t, "version", answer["version"], version)
	expect(t, "hostname", answer["hostname"], hostname)
	expect(t, "mac over loopback", answer["mac"], "")
}

func TestStatusJSON(t *testing.T) {
	_, server := newAgent(t, "secret")
	_, answer := send(t, "GET", server.URL+"/status", "Bearer secret", "", "")
	checkIdentity(t, answer, 4)
}

func TestPairRejectsBadRequests(t *testing.T) {
	_, server := newAgent(t, "") // fails the test if a popup is shown
	tests := []struct {
		contentType, body string
		want              int
	}{
		{"", `{"code":"1234"}`, 415},
		{"text/plain", `{"code":"1234"}`, 415},
		{"application/json", ``, 400},
		{"application/json", `{}`, 400},
		{"application/json", `{"code":1234}`, 400},
		{"application/json", `{"code":"123"}`, 400},
		{"application/json", `{"code":"12345"}`, 400},
		{"application/json", `{"code":"1234\n"}`, 400},
		{"application/json", `{"code":"١٢٣٤"}`, 400},
		{"application/json", `{"code":"1234"}` + strings.Repeat(" ", 2000), 400},
	}
	for _, tt := range tests {
		code, _ := send(t, "POST", server.URL+"/pair", "", tt.contentType, tt.body)
		expect(t, tt.contentType+" "+tt.body, code, tt.want)
	}
}

func TestPairConfirmAndUnpair(t *testing.T) {
	a, server := newAgent(t, "")
	a.ask = func(ip, code string) (bool, error) {
		expect(t, "popup ip", ip, "127.0.0.1")
		expect(t, "popup code", code, "1234")
		return true, nil
	}
	code, answer := send(t, "POST", server.URL+"/pair", "", "application/json; charset=utf-8", `{"code":"1234"}`)
	expect(t, "pair", code, 200)
	checkIdentity(t, answer, 5)
	first, _ := answer["key"].(string)
	if !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(first) {
		t.Errorf("bad key %q", first)
	}
	expect(t, "file while pending", savedKey(t, a), "")

	_, second := pair(t, server)
	expect(t, "replaced key", getStatus(t, server, first), 401)
	expect(t, "pending key", getStatus(t, server, second), 200)
	expect(t, "file after confirm", savedKey(t, a), second)
	expect(t, "confirmed key again", getStatus(t, server, second), 200)

	code, _ = pair(t, server)
	expect(t, "pair when paired", code, 409)

	code, _ = send(t, "POST", server.URL+"/unpair", "Bearer "+second, "", "")
	expect(t, "unpair", code, 204)
	expect(t, "file after unpair", savedKey(t, a), "")
	expect(t, "key after unpair", getStatus(t, server, second), 401)
	code, _ = pair(t, server)
	expect(t, "pair again", code, 200)
}

func TestEmptyKeyNeverAuthenticates(t *testing.T) {
	a, _ := newAgent(t, "")
	// Called directly, because an HTTP client would trim the trailing space.
	for _, header := range []string{"", "Bearer", "Bearer ", "Bearer  "} {
		if ok, err := a.authorize(header); ok || err != nil {
			t.Errorf("header %q: got %v, %v", header, ok, err)
		}
	}
}

func TestKeyWriteFailure(t *testing.T) {
	a, server := newAgent(t, "")
	a.ask = approve
	_, key := pair(t, server)
	os.Remove(a.keyFile)
	expect(t, "confirm without file", getStatus(t, server, key), 500)
	if _, err := os.Stat(a.keyFile); !os.IsNotExist(err) {
		t.Error("the agent created key.txt")
	}
	os.WriteFile(a.keyFile, nil, 0o600)
	expect(t, "confirm retry", getStatus(t, server, key), 200)

	os.Remove(a.keyFile)
	code, _ := send(t, "POST", server.URL+"/unpair", "Bearer "+key, "", "")
	expect(t, "unpair without file", code, 500)
	expect(t, "still paired", getStatus(t, server, key), 200)
}

func TestPairDeclinedThenCooldown(t *testing.T) {
	a, server := newAgent(t, "")
	a.ask = func(ip, code string) (bool, error) { return false, nil }
	code, _ := pair(t, server)
	expect(t, "declined", code, 403)

	a.ask = approve
	code, _ = pair(t, server)
	expect(t, "during cooldown", code, 429)

	a.mu.Lock()
	if left := time.Until(a.cooldownUntil); left < 20*time.Second || left > 30*time.Second {
		t.Errorf("cooldown left: %v", left)
	}
	a.cooldownUntil = time.Now()
	a.mu.Unlock()
	code, _ = pair(t, server)
	expect(t, "after cooldown", code, 200)
}

func TestPairWithoutUser(t *testing.T) {
	a, server := newAgent(t, "")
	a.ask = func(ip, code string) (bool, error) { return false, errors.New("nobody is signed in") }
	for range 2 { // no cooldown after 503
		code, _ := pair(t, server)
		expect(t, "nobody signed in", code, 503)
	}
}

func TestPairWhilePopupOpen(t *testing.T) {
	a, server := newAgent(t, "")
	a.ask = approve
	_, earlier := pair(t, server)

	opened, answer := make(chan bool), make(chan bool)
	a.ask = func(ip, code string) (bool, error) {
		opened <- true
		return <-answer, nil
	}
	result := make(chan int)
	go func() {
		code, _ := pair(t, server)
		result <- code
	}()
	<-opened
	code, _ := pair(t, server)
	expect(t, "second request", code, 429)

	expect(t, "earlier key confirms", getStatus(t, server, earlier), 200)
	answer <- true
	expect(t, "Yes after pairing ended", <-result, 409)
	expect(t, "earlier key still valid", getStatus(t, server, earlier), 200)
}

func TestPairOutlivesServerTimeouts(t *testing.T) {
	a, _ := newAgent(t, "")
	a.ask = func(ip, code string) (bool, error) {
		time.Sleep(1500 * time.Millisecond)
		return true, nil
	}
	server := httptest.NewUnstartedServer(a.handler())
	server.Config.ReadTimeout = time.Second
	server.Config.WriteTimeout = time.Second
	server.Start()
	defer server.Close()
	code, key := pair(t, server)
	expect(t, "slow answer", code, 200)
	expect(t, "key works", getStatus(t, server, key), 200)
}

func TestDiscovery(t *testing.T) {
	a, _ := newAgent(t, "")
	listener, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	go a.serveDiscovery(listener)

	dial := func() *net.UDPConn {
		conn, err := net.DialUDP("udp4", nil, listener.LocalAddr().(*net.UDPAddr))
		if err != nil {
			t.Fatal(err)
		}
		return conn
	}
	ask := func(request string, wait time.Duration) []byte {
		conn := dial()
		defer conn.Close()
		conn.Write([]byte(request))
		conn.SetReadDeadline(time.Now().Add(wait))
		buf := make([]byte, 1500)
		n, _ := conn.Read(buf)
		return buf[:n]
	}
	expectAnswer := func() {
		t.Helper()
		var answer map[string]any
		if err := json.Unmarshal(ask(discoverRequest, 5*time.Second), &answer); err != nil {
			t.Fatal("no valid answer: ", err)
		}
		checkIdentity(t, answer, 5)
		expect(t, "port", answer["port"], float64(9770))
	}

	expectAnswer()
	for _, wrong := range []string{"", "hello", discoverRequest + "\n", discoverRequest[1:]} {
		if got := ask(wrong, 200*time.Millisecond); len(got) > 0 {
			t.Errorf("answered %q", wrong)
		}
	}

	// Both make the next read fail on Windows: an oversized datagram and a sender that is gone.
	ask(strings.Repeat("x", 5000), 50*time.Millisecond)
	gone := dial()
	gone.Write([]byte(discoverRequest))
	gone.Close()
	expectAnswer()

	a.mu.Lock()
	a.key = "secret"
	a.mu.Unlock()
	if got := ask(discoverRequest, 200*time.Millisecond); len(got) > 0 {
		t.Error("answered while paired")
	}
}

func TestMACOf(t *testing.T) {
	if got := macOf(net.ParseIP("192.0.2.1")); got != "" {
		t.Errorf("unowned address: got %q", got)
	}
	interfaces, err := net.Interfaces()
	if err != nil {
		t.Fatal(err)
	}
	for _, i := range interfaces {
		addrs, _ := i.Addrs()
		if len(addrs) > 0 && len(i.HardwareAddr) > 0 {
			expect(t, i.Name, macOf(addrs[0].(*net.IPNet).IP), i.HardwareAddr.String())
			return
		}
	}
	t.Skip("no interface with a MAC and an address")
}
