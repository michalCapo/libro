package components

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestThemeWatchStops(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake gsettings is a shell script")
	}
	dir := t.TempDir()
	script := "#!/bin/sh\necho \"color-scheme: 'prefer-dark'\"\nexec sleep 60\n"
	if err := os.WriteFile(filepath.Join(dir, "gsettings"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	changed := make(chan struct{}, 1)
	stop := WatchGnomeTheme(func() {
		select {
		case changed <- struct{}{}:
		default:
		}
	})
	select {
	case <-changed:
	case <-time.After(5 * time.Second):
		t.Fatal("a theme change was not reported")
	}
	stopped := make(chan struct{})
	go func() { stop(); close(stopped) }()
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("stop did not end the watcher")
	}
	stop()
}
