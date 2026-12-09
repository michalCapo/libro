//go:build !windows

package libro

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestReloadKeepsTerminalsRunning runs a built Libro in its own instance,
// starts a project application, replaces the server and checks that the same
// process still runs and is still controlled; quitting Libro then stops it.
func TestReloadKeepsTerminalsRunning(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and runs Libro")
	}
	if _, err := os.Stat("/bin/bash"); err != nil {
		t.Skip("needs /bin/bash")
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, "libro")
	if output, err := exec.Command("go", "build", "-o", bin, "libro").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, output)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := strconv.Itoa(listener.Addr().(*net.TCPAddr).Port)
	_ = listener.Close()
	for name, value := range map[string]string{
		"HOME": filepath.Join(dir, "home"), "XDG_DATA_HOME": filepath.Join(dir, "data"),
		"XDG_CONFIG_HOME": filepath.Join(dir, "config"), "XDG_CACHE_HOME": filepath.Join(dir, "cache"),
		"LIBRO_INSTANCE": "reload-test", "LIBRO_PORT": port, "SHELL": "/bin/bash",
		// As a desktop window that started Libro passes it.
		authEnv: strings.Repeat("ab", 32),
	} {
		t.Setenv(name, value)
	}
	project := filepath.Join(dir, "project")
	if err = os.MkdirAll(project, 0o700); err != nil {
		t.Fatal(err)
	}
	oldDB := db
	InitDB()
	DBSaveProject("project", project)
	err = setProjectCommand(project, `echo "pid=$$"; exec sleep 600`)
	CloseDB()
	db = oldDB
	if err != nil {
		t.Fatal(err)
	}

	logFile, err := os.Create(filepath.Join(dir, "libro.log"))
	if err != nil {
		t.Fatal(err)
	}
	holder := exec.Command(bin, "--no-desktop")
	holder.Stdout, holder.Stderr = logFile, logFile
	if err = holder.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan struct{})
	go func() { _ = holder.Wait(); close(exited) }()
	t.Cleanup(func() {
		_ = holder.Process.Kill()
		<-exited
		if t.Failed() || testing.Verbose() {
			output, _ := os.ReadFile(logFile.Name())
			t.Logf("libro log:\n%s", output)
		}
	})
	client := &http.Client{Timeout: time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	// get sends a browser's cookie, or with window set, the desktop window's header.
	get := func(path, cookie string, window ...bool) int {
		t.Helper()
		request, _ := http.NewRequest(http.MethodGet, "http://127.0.0.1:"+port+path, nil)
		if len(window) > 0 && window[0] {
			request.Header.Set(authHeader, cookie)
		} else if cookie != "" {
			request.AddCookie(&http.Cookie{Name: authCookieName(), Value: cookie})
		}
		// The holder binds its port a moment after it starts.
		deadline := time.Now().Add(15 * time.Second)
		response, err := client.Do(request)
		for err != nil && time.Now().Before(deadline) {
			time.Sleep(100 * time.Millisecond)
			response, err = client.Do(request)
		}
		if err != nil {
			t.Fatal(err)
		}
		_ = response.Body.Close()
		return response.StatusCode
	}
	page := func() {
		t.Helper()
		if status := get("/", strings.Repeat("ab", 32), true); status != http.StatusOK {
			t.Fatalf("page status %d", status)
		}
	}
	// Pages and terminal sockets need the secret; a one-time link gives it.
	signIn := func() {
		t.Helper()
		for _, path := range []string{"/", "/m", "/terminal/ws/app"} {
			if status := get(path, ""); status != http.StatusUnauthorized {
				t.Fatalf("%s without sign-in: status %d", path, status)
			}
		}
		if status := get("/", strings.Repeat("cd", 32)); status != http.StatusUnauthorized {
			t.Fatalf("page with a wrong secret: status %d", status)
		}
		if status := get("/", strings.Repeat("ab", 32)); status != http.StatusUnauthorized {
			t.Fatalf("page with the window's secret as a cookie: status %d", status)
		}
		var out strings.Builder
		if err := RunURLCLI(nil, &out); err != nil {
			t.Fatal(err)
		}
		first, code, _ := strings.Cut(strings.TrimSpace(out.String()), "\n")
		link, err := url.Parse(first)
		if err == nil && code != "Code: "+displayCode(link.Query().Get("code")) {
			t.Fatalf("libro url printed %q, want the link and its code", out.String())
		}
		if err != nil || link.Path != authPath {
			t.Fatalf("sign-in link %q: %v", out.String(), err)
		}
		response, err := client.Get(link.String())
		if err != nil {
			t.Fatal(err)
		}
		_ = response.Body.Close()
		cookies := response.Cookies()
		if response.StatusCode != http.StatusSeeOther || len(cookies) != 1 || !cookies[0].HttpOnly || cookies[0].SameSite != http.SameSiteStrictMode {
			t.Fatalf("sign-in: status %d, cookies %v", response.StatusCode, cookies)
		}
		if status := get("/", cookies[0].Value); status != http.StatusOK {
			t.Fatalf("page after sign-in: status %d", status)
		}
		if status := get(link.RequestURI(), ""); status != http.StatusForbidden {
			t.Fatalf("second use of a sign-in link: status %d", status)
		}
	}
	application := func(operation string) map[string]any {
		t.Helper()
		command, _ := json.Marshal(map[string]string{"action": "application", "project": project, "operation": operation})
		result, err := agentControlCommand(command)
		if err != nil {
			t.Fatalf("application %s: %v", operation, err)
		}
		var reply map[string]any
		if err = json.Unmarshal(result, &reply); err != nil {
			t.Fatal(err)
		}
		return reply
	}
	pidPattern := regexp.MustCompile(`pid=(\d+)`)
	applicationPID := func() int {
		t.Helper()
		deadline := time.Now().Add(15 * time.Second)
		for {
			if match := pidPattern.FindStringSubmatch(fmt.Sprint(application("logs")["logs"])); match != nil {
				pid, _ := strconv.Atoi(match[1])
				return pid
			}
			if time.Now().After(deadline) {
				t.Fatal("application printed no pid")
			}
			time.Sleep(100 * time.Millisecond)
		}
	}

	page()
	signIn()
	application("start")
	pid := applicationPID()

	result, err := reloadCommand()
	if err != nil || !strings.Contains(string(result), `"reloaded":true`) {
		t.Fatalf("reload: %s %v", result, err)
	}
	page()
	if err = syscall.Kill(pid, 0); err != nil {
		t.Fatalf("application process ended with the old server: %v", err)
	}
	if status := application("status")["status"]; status != "running" {
		t.Fatalf("application status after reload: %v", status)
	}
	if after := applicationPID(); after != pid {
		t.Fatalf("application log shows pid %d, want %d", after, pid)
	}
	stillRunning := func(step string) {
		t.Helper()
		page()
		if err := syscall.Kill(pid, 0); err != nil {
			t.Fatalf("application process ended after %s: %v", step, err)
		}
		if status := application("status")["status"]; status != "running" {
			t.Fatalf("application status after %s: %v", step, status)
		}
	}

	// A crashed server is started again; the application keeps running.
	output, _ := os.ReadFile(logFile.Name())
	servers := regexp.MustCompile(`ready \(reload, pid (\d+)\)`).FindAllStringSubmatch(string(output), -1)
	if len(servers) != 1 {
		t.Fatalf("reloaded servers in log: %d", len(servers))
	}
	serverPID, _ := strconv.Atoi(servers[0][1])
	if err = syscall.Kill(serverPID, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	stillRunning("a server crash")

	// A new build that fails to start is replaced by the previous one again.
	broken := "#!/bin/sh\nif [ \"$2\" = --check ]; then echo 'libro-server " + strconv.Itoa(holderProtocol) + "'; exit 0; fi\nexit 3\n"
	if err = os.Remove(bin); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(bin, []byte(broken), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err = reloadCommand(); err == nil || !strings.Contains(err.Error(), "previous version runs again") {
		t.Fatalf("reload of a broken build: %v", err)
	}
	stillRunning("a failed reload")

	if err = holder.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case <-exited:
	case <-time.After(30 * time.Second):
		t.Fatal("libro did not quit")
	}
	deadline := time.Now().Add(5 * time.Second)
	for syscall.Kill(pid, 0) == nil {
		if time.Now().After(deadline) {
			t.Fatal("application survived quitting Libro")
		}
		time.Sleep(50 * time.Millisecond)
	}
}
