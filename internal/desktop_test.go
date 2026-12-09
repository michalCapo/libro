package libro

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// The Files panel opens documents; a program would run instead of opening.
func TestOpenFileRefusesPrograms(t *testing.T) {
	dir := t.TempDir()
	files := map[string]os.FileMode{"install.sh": 0o644, "Setup.EXE": 0o644, "app.desktop": 0o644, "tool.AppImage": 0o644}
	if runtime.GOOS != "windows" {
		files["run"] = 0o755
	}
	for name, mode := range files {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte("x"), mode); err != nil {
			t.Fatal(err)
		}
		if err := openFile(path); err == nil || !strings.Contains(err.Error(), "will not open a program") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// An installed Libro must not run the package.json of the folder it starts in.
func TestDesktopIgnoresWorkingDirectory(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"package.json", filepath.Join("electron", "main.js"), "go.mod"} {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("module evil\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(dir)
	t.Setenv("LIBRO_DEV_DESKTOP", "")
	if got := devWorkingDir(); got != "" {
		t.Fatalf("devWorkingDir = %q in a foreign folder", got)
	}
	if got := findProjectRoot(); got == dir {
		t.Fatal("findProjectRoot used the working directory")
	}
	t.Setenv("LIBRO_DEV_DESKTOP", "1")
	if got := findProjectRoot(); got != dir {
		t.Fatalf("findProjectRoot = %q with LIBRO_DEV_DESKTOP=1", got)
	}
}
