package libro

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"libro/internal/components"
	"libro/internal/version"
)

// holder is the process `libro` runs. It owns the HTTP port, every terminal
// and the desktop window, and runs the server (`libro serve`) as a child it
// can replace with a newly installed build while terminals keep running.
type holder struct {
	tm      *components.TerminalManager
	token   string // shared with the server only
	auth    *frontAuth
	rpcURL  string
	stable  string // the installed binary; a reload starts the build found there
	dataDir string
	desktop bool

	eventsMu    sync.Mutex
	events      []holderEvent
	eventSignal chan struct{}

	mu         sync.Mutex
	serverAddr string        // empty while no server is ready
	gate       chan struct{} // closed while serverAddr is set
	proc       *serverProcess
	proxies    map[string]*httputil.ReverseProxy
	quitting   bool
	inflight   int           // control requests the server is answering
	drained    chan struct{} // closed when inflight drops to zero during a stop
	crashes    []time.Time

	// swapMu allows one server start, reload or restart at a time.
	swapMu   sync.Mutex
	current  string // server binary in use
	previous string // last binary that ran, for a return after a failed reload

	quitOnce       sync.Once
	controlCleanup func()
}

type serverProcess struct {
	cmd      *exec.Cmd
	exited   chan struct{}
	code     int
	ready    chan string
	wasReady atomic.Bool
	expected atomic.Bool // the holder stopped it
}

// RunHolder starts Libro: the holder, its server and, with desktop, the window.
func RunHolder(desktop bool) error {
	front, err := net.Listen("tcp", listenAddress())
	if err != nil {
		return fmt.Errorf("start Libro on port %s: %w", Port(), err)
	}
	defer func() { _ = front.Close() }()
	stable, err := os.Executable()
	if err != nil {
		return err
	}
	dataDir, err := libroDataDir()
	if err != nil {
		return err
	}
	var secret [32]byte
	if _, err = rand.Read(secret[:]); err != nil {
		return err
	}
	auth, err := newFrontAuth(dataDir)
	if err != nil {
		return err
	}
	// Terminals and the server inherit the user's shell PATH and the bundled tools.
	addShellPath()
	installBundledTools()
	h := &holder{
		tm: components.NewTerminalManager(), token: hex.EncodeToString(secret[:]), auth: auth,
		stable: stable, dataDir: dataDir, desktop: desktop,
		eventSignal: make(chan struct{}, 1), gate: make(chan struct{}),
		proxies: make(map[string]*httputil.ReverseProxy),
	}
	h.tm.SetReplayOutput(true)
	go h.forwardTerminalEvents()

	rpcListener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	h.rpcURL = "http://" + rpcListener.Addr().String()
	go func() {
		server := &http.Server{Handler: h.rpcHandler(), ReadHeaderTimeout: 5 * time.Second}
		if err := server.Serve(rpcListener); err != nil {
			log.Printf("libro: holder calls: %v", err)
		}
	}()
	if h.controlCleanup, err = startControlEndpoint(h.controlHandler); err != nil {
		return fmt.Errorf("start backend controls: %w", err)
	}
	h.handleSignals()

	defer h.shutdown()
	h.swapMu.Lock()
	if h.current, err = h.serverCopy(stable); err != nil {
		log.Printf("libro: %v; a failed reload cannot return to this build", err)
		h.current = stable
	}
	err = h.startServer(h.current, "start")
	h.pruneServerCopies()
	h.swapMu.Unlock()
	if err != nil {
		return err
	}
	if desktop {
		go func() {
			<-OpenDesktop(auth)
			h.exit(0)
		}()
		log.Printf("Libro listening on http://localhost:%s", Port())
	} else if link, err := auth.loginURL("localhost", "/"); err == nil {
		log.Printf("Libro listening on http://localhost:%s; sign in with %s (once, within %s; libro url prints a new link)", Port(), link, loginCodeTTL)
	}
	return http.Serve(front, loopbackHostOnly(phoneWebHosts(h.phonePages(), h.auth.guard(h.frontHandler()))))
}

func (h *holder) handleSignals() {
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, os.Interrupt, syscall.SIGTERM)
	go func() {
		sig := <-ch
		log.Printf("libro: received %s, stopping terminals", sig)
		h.exit(0)
	}()
}

// frontHandler serves running terminals itself and passes everything else to
// the server. While a server starts or is replaced, requests wait for it.
func (h *holder) frontHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if strings.HasPrefix(req.URL.Path, "/_libro/") {
			http.NotFound(w, req)
			return
		}
		if h.tm.ServeLiveTerminal(w, req) {
			return
		}
		// A swap waits for requests such as a Git push to finish. Sockets stay
		// open for the page's life, so they are not waited for.
		h.passOn(w, req, !strings.EqualFold(req.Header.Get("Upgrade"), "websocket"))
	})
}

// phonePages passes the phone's Browser panel pages to the server, which
// checks the phone's ticket cookie; they have no Libro sign-in and never reach
// terminals. A swap does not wait for them.
func (h *holder) phonePages() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) { h.passOn(w, req, false) })
}

// passOn sends a request to the server; a counted one holds a swap until it ends.
// While a server starts or is replaced, the request waits for it.
func (h *holder) passOn(w http.ResponseWriter, req *http.Request, counted bool) {
	ctx, cancel := context.WithTimeout(req.Context(), swapWait)
	addr, done := h.acquire(ctx, counted)
	cancel()
	if addr == "" {
		http.Error(w, "Libro is starting", http.StatusServiceUnavailable)
		return
	}
	defer done()
	h.proxy(addr).ServeHTTP(w, req)
}

// requestWait bounds how long a swap waits for running requests, and then for
// the server's own running actions; swapWait covers a whole swap, so requests
// that arrive meanwhile wait for the next server instead of failing.
const (
	requestWait = 2 * time.Minute
	swapWait    = 5 * time.Minute
)

// acquire waits for a ready server. A counted request holds a swap until done.
func (h *holder) acquire(ctx context.Context, counted bool) (string, func()) {
	for {
		h.mu.Lock()
		addr, gate := h.serverAddr, h.gate
		if addr != "" {
			if !counted {
				h.mu.Unlock()
				return addr, func() {}
			}
			h.inflight++
			h.mu.Unlock()
			return addr, func() {
				h.mu.Lock()
				h.inflight--
				if h.inflight == 0 && h.drained != nil {
					close(h.drained)
					h.drained = nil
				}
				h.mu.Unlock()
			}
		}
		h.mu.Unlock()
		select {
		case <-gate:
		case <-ctx.Done():
			return "", func() {}
		}
	}
}

func (h *holder) proxy(addr string) *httputil.ReverseProxy {
	h.mu.Lock()
	defer h.mu.Unlock()
	if proxy := h.proxies[addr]; proxy != nil {
		return proxy
	}
	target := &url.URL{Scheme: "http", Host: addr}
	proxy := &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(target)
			// The server checks the address the page used.
			r.Out.Host = r.In.Host
			r.Out.Header.Set(holderHeader, h.token)
		},
		FlushInterval: -1,
	}
	h.proxies = map[string]*httputil.ReverseProxy{addr: proxy}
	return proxy
}

// controlHandler answers agent tools. The holder keeps one control address for
// its whole life and passes commands to the current server, so tools keep
// working while the server is replaced; a command waits and runs once.
func (h *holder) controlHandler(token string) http.Handler {
	client := &http.Client{Transport: &http.Transport{Proxy: nil}}
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if !authorized(req, token) {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if req.Method != http.MethodPost || req.URL.Path != "/" {
			http.Error(w, "expected POST /", http.StatusMethodNotAllowed)
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, req.Body, 1<<20))
		if err != nil {
			http.Error(w, "request too large", http.StatusRequestEntityTooLarge)
			return
		}
		var command struct {
			Action string `json:"action"`
		}
		_ = json.Unmarshal(body, &command)
		if command.Action == "auth-secret" {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"result": map[string]string{"secret": h.auth.secret}})
			return
		}
		if command.Action == "login-url" {
			link, err := h.auth.loginURL("127.0.0.1", "/")
			reply := map[string]any{"result": map[string]string{"url": link}}
			if err != nil {
				reply = map[string]any{"error": err.Error()}
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(reply)
			return
		}
		if command.Action == "reload" {
			result, err := h.reload()
			reply := map[string]any{"result": result}
			if err != nil {
				reply["error"] = err.Error()
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(reply)
			return
		}
		ctx, cancel := context.WithTimeout(req.Context(), swapWait)
		addr, done := h.acquire(ctx, true)
		cancel()
		if addr == "" {
			http.Error(w, "Libro is not ready", http.StatusServiceUnavailable)
			return
		}
		defer done()
		forward, err := http.NewRequestWithContext(req.Context(), http.MethodPost, "http://"+addr+"/_libro/control/", bytes.NewReader(body))
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		forward.Header.Set("Authorization", "Bearer "+h.token)
		forward.Header.Set("Content-Type", "application/json")
		response, err := client.Do(forward)
		if err != nil {
			http.Error(w, "backend control disconnected", http.StatusBadGateway)
			return
		}
		defer func() { _ = response.Body.Close() }()
		w.Header().Set("Content-Type", response.Header.Get("Content-Type"))
		w.WriteHeader(response.StatusCode)
		_, _ = io.Copy(w, response.Body)
	})
}

// serverReady is called by a starting server once its workspace is restored.
func (h *holder) serverReady(addr string) {
	h.mu.Lock()
	proc := h.proc
	h.mu.Unlock()
	if proc != nil {
		select {
		case proc.ready <- addr:
		default:
		}
	}
}

// startServer runs binary as the server and waits until it is ready. The
// caller holds swapMu. reason tells the server why it starts: start, reload or restart.
func (h *holder) startServer(binary, reason string) error {
	cmd := exec.Command(binary, "serve")
	desktop := "0"
	if h.desktop {
		desktop = "1"
	}
	cmd.Env = append(os.Environ(), "LIBRO_HOLDER_URL="+h.rpcURL, "LIBRO_HOLDER_TOKEN="+h.token, "LIBRO_SERVER_START="+reason, "LIBRO_DESKTOP="+desktop, "LIBRO_INSTALLED="+h.stable)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	proc := &serverProcess{cmd: cmd, exited: make(chan struct{}), ready: make(chan string, 1)}
	h.mu.Lock()
	if h.quitting {
		h.mu.Unlock()
		return errors.New("libro is quitting")
	}
	h.proc = proc
	h.mu.Unlock()
	if err := cmd.Start(); err != nil {
		close(proc.exited)
		return fmt.Errorf("start Libro server: %w", err)
	}
	go func() {
		_ = cmd.Wait()
		proc.code = cmd.ProcessState.ExitCode()
		close(proc.exited)
		h.serverExited(proc)
	}()
	select {
	case addr := <-proc.ready:
		h.mu.Lock()
		// From here serverExited handles an exit; one before is this call's failure.
		proc.wasReady.Store(true)
		select {
		case <-proc.exited:
			h.mu.Unlock()
			return fmt.Errorf("libro server exited with code %d when it was ready", proc.code)
		default:
		}
		if h.serverAddr == "" {
			close(h.gate)
		}
		h.serverAddr = addr
		h.mu.Unlock()
		log.Printf("libro: server %s ready (%s, pid %d)", filepath.Base(binary), reason, cmd.Process.Pid)
		return nil
	case <-proc.exited:
		return fmt.Errorf("libro server exited with code %d before it was ready", proc.code)
	case <-time.After(time.Minute):
		proc.expected.Store(true)
		_ = cmd.Process.Kill()
		<-proc.exited
		return errors.New("libro server did not get ready in time")
	}
}

// stopServer asks the server to quit: detach leaves the terminals running for
// the next server, shutdown stops them. New requests wait meanwhile.
func (h *holder) stopServer(action string) {
	h.mu.Lock()
	proc, addr := h.proc, h.serverAddr
	if h.serverAddr != "" {
		h.serverAddr = ""
		h.gate = make(chan struct{})
	}
	drained := make(chan struct{})
	if h.inflight == 0 {
		close(drained)
	} else {
		h.drained = drained
	}
	h.mu.Unlock()
	if proc == nil {
		return
	}
	proc.expected.Store(true)
	select {
	case <-proc.exited:
		return
	default:
	}
	// Requests the server already runs finish first; new ones wait for the next server.
	select {
	case <-drained:
	case <-time.After(requestWait):
	}
	if addr != "" {
		req, err := http.NewRequest(http.MethodPost, "http://"+addr+"/_libro/holder", strings.NewReader(`"`+action+`"`))
		if err == nil {
			req.Header.Set("Authorization", "Bearer "+h.token)
			// The server waits for its own running actions first.
			client := &http.Client{Transport: &http.Transport{Proxy: nil}, Timeout: requestWait}
			if response, err := client.Do(req); err == nil {
				_ = response.Body.Close()
			}
		}
	}
	select {
	case <-proc.exited:
	case <-time.After(30 * time.Second):
		log.Printf("libro: server did not stop; killing it")
		_ = proc.cmd.Process.Kill()
		<-proc.exited
	}
}

// serverExited restarts a server that crashed. A server that quit on its own
// (exit code 0, for example after SIGTERM) quits Libro.
func (h *holder) serverExited(proc *serverProcess) {
	if proc.expected.Load() || !proc.wasReady.Load() {
		return
	}
	h.mu.Lock()
	current := h.proc == proc && !h.quitting
	if current && h.serverAddr != "" {
		h.serverAddr = ""
		h.gate = make(chan struct{})
	}
	h.mu.Unlock()
	if !current {
		return
	}
	if proc.code == 0 {
		h.exit(0)
		return
	}
	h.swapMu.Lock()
	defer h.swapMu.Unlock()
	// A reload or quit may have replaced the server meanwhile.
	h.mu.Lock()
	current = h.proc == proc && !h.quitting
	h.mu.Unlock()
	if !current {
		return
	}
	log.Printf("libro: server exited with code %d; starting it again", proc.code)
	now := time.Now()
	h.crashes = append(h.crashes, now)
	recent := h.crashes[:0]
	for _, at := range h.crashes {
		if now.Sub(at) < time.Minute {
			recent = append(recent, at)
		}
	}
	h.crashes = recent
	binary := h.current
	if len(recent) >= 3 {
		if h.previous == "" {
			log.Printf("libro: server keeps crashing; quitting")
			go h.exit(1)
			return
		}
		log.Printf("libro: server keeps crashing; returning to the previous version")
		binary, h.current, h.previous = h.previous, h.previous, ""
		h.crashes = nil
	}
	if err := h.startServer(binary, "restart"); err != nil {
		log.Printf("libro: %v; quitting", err)
		go h.exit(1)
	}
}

// reload replaces the server with the build installed now. Terminals, agents
// and applications keep running; pages reload with the new version. A build
// that cannot run beside this holder needs a full restart, and a build that
// fails to start is replaced by the previous one again.
func (h *holder) reload() (map[string]any, error) {
	h.swapMu.Lock()
	defer h.swapMu.Unlock()
	// The copy is what runs, so it is what gets checked.
	next, err := h.serverCopy(h.stable)
	if err != nil {
		return nil, err
	}
	restartNeeded, err := checkServerBinary(next)
	if err != nil {
		return nil, err
	}
	old := h.current
	h.stopServer("detach")
	if err := h.startServer(next, "reload"); err != nil {
		log.Printf("libro: new version failed: %v; starting the previous version", err)
		if err2 := h.startServer(old, "reload"); err2 != nil {
			log.Printf("libro: previous version failed too: %v; quitting", err2)
			go h.exit(1)
			return nil, fmt.Errorf("new version failed (%v) and the previous version failed too (%v)", err, err2)
		}
		return nil, fmt.Errorf("new version failed to start (%v); the previous version runs again", err)
	}
	if next != old {
		h.previous, h.current = old, next
	}
	h.pruneServerCopies()
	return map[string]any{"reloaded": true, "restartNeeded": restartNeeded}, nil
}

// checkServerBinary runs `serve --check` of the installed build. Builds from
// before the holder, or with another protocol, need a full restart.
// It reports whether the build changes code the holder runs, which only a
// full restart loads.
func checkServerBinary(binary string) (bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	output, err := exec.CommandContext(ctx, binary, "serve", "--check").Output()
	if err != nil || strings.TrimSpace(string(output)) != fmt.Sprintf("libro-server %d", holderProtocol) {
		return false, errors.New("the installed Libro cannot replace the running server; restart Libro (libro restart)")
	}
	output, err = exec.CommandContext(ctx, binary, "serve", "--holder-code").Output()
	holder := strings.TrimSpace(string(output))
	return err == nil && holder != "" && version.Holder != "" && holder != version.Holder, nil
}

// serverCopy copies the installed binary next to the data, named by its
// content, so a later install cannot take away the build a return needs.
func (h *holder) serverCopy(binary string) (string, error) {
	data, err := os.ReadFile(binary)
	if err != nil {
		return "", fmt.Errorf("copy server: %w", err)
	}
	sum := sha256.Sum256(data)
	name := "libro-" + hex.EncodeToString(sum[:6])
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	dir := h.serversDir()
	path := filepath.Join(dir, name)
	if _, err := os.Stat(path); err == nil {
		return path, nil
	}
	if err = os.MkdirAll(dir, 0o700); err == nil {
		var file *os.File
		if file, err = os.CreateTemp(dir, ".libro-*"); err == nil {
			_, err = file.Write(data)
			if closeErr := file.Close(); err == nil {
				err = closeErr
			}
			if err == nil {
				err = os.Chmod(file.Name(), 0o755)
			}
			if err == nil {
				err = os.Rename(file.Name(), path)
			}
			if err != nil {
				_ = os.Remove(file.Name())
			}
		}
	}
	if err != nil {
		return "", fmt.Errorf("copy server: %w", err)
	}
	return path, nil
}

// serversDir holds this holder's server copies. Holders of one instance on
// other ports, such as development instances of several threads, keep their own.
func (h *holder) serversDir() string {
	return filepath.Join(h.dataDir, "servers", Port())
}

// pruneServerCopies keeps the copies of the current and the previous server.
func (h *holder) pruneServerCopies() {
	dir := h.serversDir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		path := filepath.Join(dir, entry.Name())
		if path != h.current && path != h.previous {
			_ = os.Remove(path)
		}
	}
}

// shutdown stops every terminal, then the server; it runs once. Terminals
// stop first because a closing window may kill Libro soon after; the server
// still receives their agents' last sessions when it stops.
func (h *holder) shutdown() {
	h.quitOnce.Do(func() {
		h.mu.Lock()
		h.quitting = true
		h.mu.Unlock()
		h.tm.StopAll()
		h.swapMu.Lock()
		h.stopServer("shutdown")
		h.swapMu.Unlock()
		if h.controlCleanup != nil {
			h.controlCleanup()
		}
	})
}

func (h *holder) exit(code int) {
	h.shutdown()
	os.Exit(code)
}
