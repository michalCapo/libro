package libro

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestBackendAttachmentStorage(t *testing.T) {
	setupControlState(t)
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	// Keep the user's real cache safe on every OS.
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	t.Setenv("LOCALAPPDATA", t.TempDir())
	t.Setenv("LIBRO_INSTANCE", "")
	dir, err := attachmentDir()
	if err != nil {
		t.Fatal(err)
	}
	dataDir, _ := libroDataDir()
	expired, legacy := filepath.Join(dir, "page-old"), filepath.Join(dataDir, "attachments", "page-old")
	for _, path := range []string{expired, legacy} {
		if err := os.MkdirAll(path, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	old := time.Now().Add(-attachmentMaxAge - time.Hour)
	if err := os.Chtimes(expired, old, old); err != nil {
		t.Fatal(err)
	}
	sm.Get("test").Apps = []Application{{ID: "browser", Type: AppTypeURL}, {ID: "agent", Type: AppTypeTerminal}}
	png, err := os.ReadFile("../winres/icon16.png")
	if err != nil {
		t.Fatal(err)
	}
	upload := func(id, origin string, images ...[]byte) *httptest.ResponseRecorder {
		t.Helper()
		var body bytes.Buffer
		form := multipart.NewWriter(&body)
		for _, image := range images {
			file, err := form.CreateFormFile("images", "../../same-name.png")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := file.Write(image); err != nil {
				t.Fatal(err)
			}
		}
		if err := form.Close(); err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, "http://libro.test/attachments?sid=test&id="+id, &body)
		req.Header.Set("Origin", origin)
		req.Header.Set("Content-Type", form.FormDataContentType())
		response := httptest.NewRecorder()
		saveBackendAttachments(response, req)
		return response
	}
	response := upload("browser", "http://libro.test", png, png)
	if response.Code != http.StatusOK {
		t.Fatalf("upload status: %d", response.Code)
	}
	for _, path := range []string{expired, filepath.Dir(legacy)} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatal("old attachments were kept")
		}
	}
	var result struct{ Paths []string }
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Paths) != 2 || result.Paths[0] == result.Paths[1] {
		t.Fatal("duplicate attachment names overwrote each other")
	}
	for _, path := range result.Paths {
		content, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(content, png) {
			t.Fatal("attachment pixels changed")
		}
		if runtime.GOOS == "windows" {
			continue
		}
		info, err := os.Stat(path)
		if err != nil || info.Mode().Perm() != 0o600 {
			t.Fatal("attachment was not private")
		}
		info, err = os.Stat(filepath.Dir(path))
		if err != nil || info.Mode().Perm() != 0o700 {
			t.Fatal("attachment directory was not private")
		}
	}
	// The phone sends pictures for a terminal, which cannot take a pasted picture there.
	if response := upload("agent", "http://libro.test", png); response.Code != http.StatusOK {
		t.Fatalf("terminal upload status: %d", response.Code)
	}
	for _, test := range []struct {
		id, origin string
		images     [][]byte
		status     int
	}{
		{"missing", "http://libro.test", [][]byte{png}, http.StatusForbidden},
		{"browser", "http://foreign.test", [][]byte{png}, http.StatusForbidden},
		{"browser", "", [][]byte{png}, http.StatusForbidden},
		{"browser", "http://libro.test", nil, http.StatusBadRequest},
		{"browser", "http://libro.test", [][]byte{png, []byte("invalid PNG")}, http.StatusBadRequest},
	} {
		if response := upload(test.id, test.origin, test.images...); response.Code != test.status {
			t.Fatalf("invalid upload status: %d", response.Code)
		}
	}
	batches, err := os.ReadDir(dir)
	if err != nil || len(batches) != 2 {
		t.Fatal("failed upload left partial files")
	}
	t.Setenv("XDG_CACHE_HOME", os.Getenv("XDG_DATA_HOME"))
	if response := upload("browser", "http://libro.test", png); response.Code != http.StatusOK {
		t.Fatal("shared data and cache folder lost new attachments")
	}
}
