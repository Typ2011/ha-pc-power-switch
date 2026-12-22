package main

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"mime"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	version         = "1.0.0"
	discoverRequest = "pc-power-switch-discover-v1"
	pairCooldown    = 30 * time.Second
)

var pairCode = regexp.MustCompile(`^[0-9]{4}$`)

type agent struct {
	port     int
	keyFile  string
	shutdown func() error
	ask      func(ip, code string) (bool, error) // shows the pairing popup

	mu            sync.Mutex
	key           string // empty in pairing mode
	pending       string // approved, but not yet used by Home Assistant
	popupOpen     bool
	cooldownUntil time.Time
}

func main() {
	port := flag.Int("port", 9770, "TCP and UDP port to listen on")
	setup := flag.String("setup", "", "used by the installer: install, network, reset or uninstall")
	flag.Parse()
	if *setup != "" {
		os.Exit(runSetup(*setup))
	}

	exe, err := os.Executable()
	if err != nil {
		log.Fatal(err)
	}
	dir := filepath.Dir(exe)

	logFile, err := os.Create(filepath.Join(dir, "agent.log"))
	if err != nil {
		log.Fatal(err)
	}
	log.SetOutput(logFile)

	keyFile := filepath.Join(dir, "key.txt")
	raw, err := os.ReadFile(keyFile)
	if err != nil {
		log.Fatal(err)
	}

	a := &agent{
		port:     *port,
		keyFile:  keyFile,
		key:      strings.TrimSpace(string(raw)),
		shutdown: shutdownPC,
		ask:      askUser,
	}

	// Not fatal: a paired PC does not need discovery.
	if conn, err := net.ListenUDP("udp4", &net.UDPAddr{Port: *port}); err != nil {
		log.Print("discovery disabled: ", err)
	} else {
		go a.serveDiscovery(conn)
	}

	server := &http.Server{
		Addr:              fmt.Sprintf(":%d", *port),
		Handler:           a.handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       2 * time.Minute,
	}
	log.Fatal(server.ListenAndServe())
}

func (a *agent) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /status", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, status(localIP(r)))
	})
	// "GET" patterns also match HEAD, which the API does not offer.
	mux.HandleFunc("HEAD /status", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusMethodNotAllowed)
	})
	mux.HandleFunc("POST /shutdown", func(w http.ResponseWriter, r *http.Request) {
		if err := a.shutdown(); err != nil {
			log.Print("shutdown failed: ", err)
			http.Error(w, "shutdown failed", http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusAccepted)
	})
	mux.HandleFunc("POST /pair", a.handlePair)
	mux.HandleFunc("POST /unpair", a.handleUnpair)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/pair" {
			ok, err := a.authorize(r.Header.Get("Authorization"))
			if err != nil {
				log.Print("cannot save key: ", err)
				http.Error(w, "cannot save key", http.StatusInternalServerError)
				return
			}
			if !ok {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
		}
		mux.ServeHTTP(w, r)
	})
}

// authorize checks the header. The first use of the pending key saves it and ends pairing mode.
func (a *agent) authorize(header string) (bool, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.key != "" {
		return matches(header, a.key), nil
	}
	if a.pending == "" || !matches(header, a.pending) {
		return false, nil
	}
	if err := writeKey(a.keyFile, a.pending); err != nil {
		return false, err
	}
	a.key, a.pending = a.pending, ""
	return true, nil
}

func matches(header, key string) bool {
	return subtle.ConstantTimeCompare([]byte(header), []byte("Bearer "+key)) == 1
}

// writeKey never creates or replaces the file, because only the installer's file has the restricted ACL.
func writeKey(path, key string) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_TRUNC, 0)
	if err != nil {
		return err
	}
	_, err = f.WriteString(key)
	return errors.Join(err, f.Sync(), f.Close())
}

func (a *agent) handlePair(w http.ResponseWriter, r *http.Request) {
	// Browsers cannot send JSON cross-site without a preflight, which this server never grants.
	if t, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); t != "application/json" {
		http.Error(w, "Content-Type must be application/json", http.StatusUnsupportedMediaType)
		return
	}
	var request struct{ Code string }
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1024))
	if err != nil || json.Unmarshal(body, &request) != nil || !pairCode.MatchString(request.Code) {
		http.Error(w, "code must be 4 digits", http.StatusBadRequest)
		return
	}

	a.mu.Lock()
	paired := a.key != ""
	busy := a.popupOpen || time.Now().Before(a.cooldownUntil)
	if !paired && !busy {
		a.popupOpen = true
	}
	a.mu.Unlock()
	if paired {
		http.Error(w, "already paired", http.StatusConflict)
		return
	}
	if busy {
		http.Error(w, "try again later", http.StatusTooManyRequests)
		return
	}

	// The server's normal timeouts would cut the connection while the popup is open.
	deadline := time.Now().Add(popupSeconds*time.Second + 15*time.Second)
	control := http.NewResponseController(w)
	err = errors.Join(control.SetReadDeadline(deadline), control.SetWriteDeadline(deadline))
	if err != nil {
		log.Print("cannot extend deadlines: ", err)
	}

	ip, _, _ := net.SplitHostPort(r.RemoteAddr)
	yes, err := a.ask(ip, request.Code)

	a.mu.Lock()
	defer a.mu.Unlock()
	a.popupOpen = false
	switch {
	case err != nil:
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
	case !yes:
		a.cooldownUntil = time.Now().Add(pairCooldown)
		http.Error(w, "not approved", http.StatusForbidden)
	case a.key != "": // an earlier pending key was used while this popup was open
		http.Error(w, "already paired", http.StatusConflict)
	default:
		raw := make([]byte, 32)
		rand.Read(raw) // never fails since Go 1.24
		a.pending = hex.EncodeToString(raw)
		answer := status(localIP(r))
		answer["key"] = a.pending
		writeJSON(w, answer)
	}
}

func (a *agent) handleUnpair(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := writeKey(a.keyFile, ""); err != nil {
		log.Print("cannot clear key: ", err)
		http.Error(w, "cannot clear key", http.StatusInternalServerError)
		return
	}
	a.key = ""
	w.WriteHeader(http.StatusNoContent)
}

// serveDiscovery lets Home Assistant find this PC while it is in pairing mode.
func (a *agent) serveDiscovery(conn *net.UDPConn) {
	buf := make([]byte, 1500)
	for {
		n, sender, err := conn.ReadFromUDP(buf)
		if errors.Is(err, net.ErrClosed) {
			return
		}
		if err != nil {
			// Windows reports oversized datagrams and unreachable earlier senders here.
			time.Sleep(100 * time.Millisecond)
			continue
		}
		a.mu.Lock()
		paired := a.key != ""
		a.mu.Unlock()
		if paired || string(buf[:n]) != discoverRequest {
			continue
		}

		// Connecting a UDP socket sends nothing, but selects the local address for this sender.
		route, err := net.DialUDP("udp4", nil, sender)
		if err != nil {
			continue
		}
		answer := status(route.LocalAddr().(*net.UDPAddr).IP)
		route.Close()
		answer["port"] = a.port
		data, _ := json.Marshal(answer)
		conn.WriteToUDP(data, sender)
	}
}

func status(local net.IP) map[string]any {
	hostname, err := os.Hostname()
	if err != nil {
		log.Print(err)
	}
	return map[string]any{
		"app":      "windows_pc_power_switch",
		"version":  version,
		"hostname": hostname,
		"mac":      macOf(local),
	}
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

func localIP(r *http.Request) net.IP {
	if addr, ok := r.Context().Value(http.LocalAddrContextKey).(*net.TCPAddr); ok {
		return addr.IP
	}
	return nil
}

// macOf returns the MAC of the interface that owns ip, or "" if there is none.
func macOf(ip net.IP) string {
	interfaces, err := net.Interfaces()
	if err != nil {
		log.Print(err)
	}
	for _, i := range interfaces {
		addrs, _ := i.Addrs()
		for _, a := range addrs {
			if n, ok := a.(*net.IPNet); ok && n.IP.Equal(ip) {
				return i.HardwareAddr.String()
			}
		}
	}
	return ""
}

func shutdownPC() error {
	// No /hybrid: Wake-on-LAN needs a full shutdown.
	cmd := exec.Command(filepath.Join(os.Getenv("SystemRoot"), "System32", "shutdown.exe"), "/s", "/f", "/t", "0")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	return cmd.Run()
}
