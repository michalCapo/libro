package libro

import (
	"encoding/json"
	"fmt"
	"image/png"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Exact page pixels still come from Electron. The backend owns their storage.
func registerBackendAttachments(app interface {
	POST(string, http.HandlerFunc)
}) {
	app.POST("/attachments", saveBackendAttachments)
}

func saveBackendAttachments(w http.ResponseWriter, req *http.Request) {
	origin, err := url.Parse(req.Header.Get("Origin"))
	if err != nil || origin.Host != req.Host || origin.Scheme != "http" && origin.Scheme != "https" {
		http.Error(w, "invalid origin", http.StatusForbidden)
		return
	}
	backendActionMu.Lock()
	_, _, _, found := sm.workspaceApp(inputSID(req.URL.Query().Get("sid")), req.URL.Query().Get("id"))
	backendActionMu.Unlock()
	// A browser panel sends page pictures; a phone's terminal sends pictures it cannot paste.
	if !found {
		http.Error(w, "select a panel", http.StatusForbidden)
		return
	}
	req.Body = http.MaxBytesReader(w, req.Body, 128<<20)
	if err := req.ParseMultipartForm(1 << 20); err != nil {
		http.Error(w, "invalid or oversized image attachments", http.StatusBadRequest)
		return
	}
	defer func() { _ = req.MultipartForm.RemoveAll() }()
	files := req.MultipartForm.File["images"]
	if len(files) == 0 || len(files) > 8 {
		http.Error(w, "attach between 1 and 8 images", http.StatusBadRequest)
		return
	}
	dir, err := attachmentDir()
	if err == nil {
		err = os.MkdirAll(dir, 0o700)
	}
	if err == nil {
		removeOldAttachments(dir)
	}
	var batch string
	if err == nil {
		batch, err = os.MkdirTemp(dir, "page-")
	}
	if err != nil {
		http.Error(w, "could not create attachment storage", http.StatusInternalServerError)
		return
	}
	complete := false
	defer func() {
		if !complete {
			_ = os.RemoveAll(batch)
		}
	}()
	paths := make([]string, 0, len(files))
	for index, file := range files {
		path := filepath.Join(batch, fmt.Sprintf("image-%d.png", index+1))
		err := func() error {
			src, err := file.Open()
			if err != nil {
				return err
			}
			defer func() { _ = src.Close() }()
			config, err := png.DecodeConfig(src)
			if err != nil || config.Width > 20000 || config.Height > 20000 {
				return fmt.Errorf("invalid PNG attachment")
			}
			if _, err := src.Seek(0, io.SeekStart); err != nil {
				return err
			}
			dst, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
			if err != nil {
				return err
			}
			_, err = io.Copy(dst, src)
			if closeErr := dst.Close(); err == nil {
				err = closeErr
			}
			return err
		}()
		if err != nil {
			http.Error(w, "could not save image attachment", http.StatusBadRequest)
			return
		}
		paths = append(paths, path)
	}
	complete = true
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"paths": paths})
}

// Agents read the images right after the send, so they are cache, not user data.
func attachmentDir() (string, error) {
	cacheDir, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(instanceDir(filepath.Join(cacheDir, "libro")), "attachments"), nil
}

// Keep a week of images so a resumed agent session can still open them.
const attachmentMaxAge = 7 * 24 * time.Hour

func removeOldAttachments(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		log.Printf("libro: clean attachments: %v", err)
		return
	}
	for _, entry := range entries {
		info, err := entry.Info()
		if err == nil && entry.IsDir() && strings.HasPrefix(entry.Name(), "page-") && time.Since(info.ModTime()) > attachmentMaxAge {
			if err := os.RemoveAll(filepath.Join(dir, entry.Name())); err != nil {
				log.Printf("libro: clean attachments: %v", err)
			}
		}
	}
	// Older versions kept the images in the data folder without any cleanup.
	dataDir, err := libroDataDir()
	if err != nil {
		return
	}
	legacy := filepath.Join(dataDir, "attachments")
	legacyInfo, err := os.Stat(legacy)
	if err != nil {
		return
	}
	if info, err := os.Stat(dir); err != nil || os.SameFile(info, legacyInfo) {
		return
	}
	if err := os.RemoveAll(legacy); err != nil {
		log.Printf("libro: clean old attachments: %v", err)
	}
}
