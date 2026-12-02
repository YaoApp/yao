package workspaces

import (
	"crypto/rand"
	"encoding/hex"
	"io"
	"net/http"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	workspace "github.com/yaoapp/yao/modules/workspace"
	"github.com/yaoapp/yao/openapi/response"
)

const maxUploadSize int64 = 2 << 30

type uploadEntry struct {
	mu     sync.Mutex
	id     string
	owner  string
	handle *workspace.Handle
	writer io.WriteCloser
	last   time.Time
	size   int64
	closed bool
}

type uploadManager struct {
	mu      sync.Mutex
	max     int
	entries map[string]*uploadEntry
}

func newUploadManager(max int) *uploadManager {
	if max <= 0 {
		max = 64
	}
	manager := &uploadManager{max: max, entries: map[string]*uploadEntry{}}
	go manager.cleanupLoop()
	return manager
}

func (m *uploadManager) cleanupLoop() {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for range ticker.C {
		cutoff := time.Now().Add(-60 * time.Second)
		m.mu.Lock()
		for _, entry := range m.entries {
			entry.mu.Lock()
			expired := !entry.closed && entry.last.Before(cutoff)
			entry.mu.Unlock()
			if expired {
				m.removeLocked(entry)
			}
		}
		m.mu.Unlock()
	}
}

func (m *uploadManager) create(owner string, handle *workspace.Handle, writer io.WriteCloser) string {
	id := newUploadID()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.evictLocked()
	m.entries[id] = &uploadEntry{id: id, owner: owner, handle: handle, writer: writer, last: time.Now()}
	return id
}

func (m *uploadManager) get(id, owner string) (*uploadEntry, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	entry, ok := m.entries[id]
	if !ok || entry.owner != owner {
		return nil, false
	}
	entry.mu.Lock()
	expired := !entry.closed && time.Since(entry.last) > 60*time.Second
	if !expired {
		entry.last = time.Now()
	}
	entry.mu.Unlock()
	if expired {
		m.removeLocked(entry)
		return nil, false
	}
	return entry, true
}

func (m *uploadManager) remove(id, owner string) (*uploadEntry, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	entry, ok := m.entries[id]
	if !ok || entry.owner != owner {
		return nil, false
	}
	delete(m.entries, id)
	return entry, true
}

func (m *uploadManager) evictLocked() {
	for len(m.entries) >= m.max {
		var oldest *uploadEntry
		for _, entry := range m.entries {
			if oldest == nil || entry.last.Before(oldest.last) {
				oldest = entry
			}
		}
		if oldest == nil {
			return
		}
		m.removeLocked(oldest)
	}
}

func (m *uploadManager) removeLocked(entry *uploadEntry) {
	delete(m.entries, entry.id)
	entry.mu.Lock()
	if !entry.closed {
		entry.closed = true
		_ = entry.writer.Close()
		_ = entry.handle.Close()
	}
	entry.mu.Unlock()
}

func newUploadID() string {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "up_" + time.Now().UTC().Format("20060102150405.000000000")
	}
	return "up_" + hex.EncodeToString(buf)
}

func (h *Handler) UploadInit(c *gin.Context) {
	p, _, ok := principal(c)
	if !ok {
		return
	}
	filePath, err := cleanFilePath(c.Query("path"), true)
	if err != nil {
		badRequest(c, err)
		return
	}
	handle, err := h.openBranch(c, p, workspace.AccessWrite)
	if err != nil {
		writeError(c, err)
		return
	}
	writer, err := handle.Create(filePath)
	if err != nil {
		_ = handle.Close()
		writeError(c, err)
		return
	}
	id := h.Uploads.create(p.UserID, handle, writer)
	response.RespondWithSuccess(c, http.StatusOK, gin.H{"upload_id": id})
}

func (h *Handler) UploadChunk(c *gin.Context) {
	p, _, ok := principal(c)
	if !ok {
		return
	}
	entry, ok := h.Uploads.get(c.Query("upload_id"), p.UserID)
	if !ok {
		response.RespondWithError(c, http.StatusNotFound, &response.ErrorResponse{Code: "upload_not_found", ErrorDescription: "upload is not active"})
		return
	}
	entry.mu.Lock()
	if entry.closed {
		entry.mu.Unlock()
		response.RespondWithError(c, http.StatusNotFound, &response.ErrorResponse{Code: "upload_not_found", ErrorDescription: "upload is not active"})
		return
	}
	entry.last = time.Now()
	written, err := io.Copy(entry.writer, io.LimitReader(c.Request.Body, maxUploadSize-entry.size+1))
	if err != nil {
		entry.mu.Unlock()
		writeError(c, err)
		return
	}
	entry.size += written
	tooLarge := entry.size > maxUploadSize
	entry.mu.Unlock()
	if tooLarge {
		if removed, ok := h.Uploads.remove(entry.id, p.UserID); ok {
			removed.mu.Lock()
			if !removed.closed {
				removed.closed = true
				_ = removed.writer.Close()
				_ = removed.handle.Close()
			}
			removed.mu.Unlock()
		}
		response.RespondWithError(c, http.StatusRequestEntityTooLarge, &response.ErrorResponse{Code: "upload_too_large", ErrorDescription: "upload exceeds size limit"})
		return
	}
	response.RespondWithSuccess(c, http.StatusOK, gin.H{"status": "chunk_received"})
}

func (h *Handler) UploadComplete(c *gin.Context) {
	p, _, ok := principal(c)
	if !ok {
		return
	}
	entry, ok := h.Uploads.remove(c.Query("upload_id"), p.UserID)
	if !ok {
		response.RespondWithError(c, http.StatusNotFound, &response.ErrorResponse{Code: "upload_not_found", ErrorDescription: "upload is not active"})
		return
	}
	entry.mu.Lock()
	defer entry.mu.Unlock()
	if entry.closed {
		response.RespondWithError(c, http.StatusNotFound, &response.ErrorResponse{Code: "upload_not_found", ErrorDescription: "upload is not active"})
		return
	}
	entry.closed = true
	if err := entry.writer.Close(); err != nil {
		_ = entry.handle.Close()
		writeError(c, err)
		return
	}
	if err := entry.handle.Close(); err != nil {
		writeError(c, err)
		return
	}
	response.RespondWithSuccess(c, http.StatusOK, gin.H{"status": "completed"})
}
