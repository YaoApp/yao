package workspaces

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	taiwstypes "github.com/yaoapp/tai-golang/types"
	taiworkspace "github.com/yaoapp/tai-golang/workspace"
	"github.com/yaoapp/yao/modules/workspace"
	"github.com/yaoapp/yao/openapi/response"
)

const (
	maxUploadFileSize   int64 = 4 << 30
	maxUploadChunkSize  int64 = 16 << 20
	uploadIdleTTL             = 15 * time.Minute
	uploadSweepInterval       = time.Minute
	maxUploadChunkCount       = 1000000
)

type uploadSession struct {
	mu          sync.Mutex
	key         string
	owner       string
	workspaceID string
	branch      string
	path        string
	uploadID    string
	totalSize   int64
	totalChunks int
	chunkSize   int64
	last        time.Time
}

type uploadManager struct {
	mu    sync.Mutex
	all   map[string]*uploadSession
	abort func(context.Context, *uploadSession) error
}

func newUploadManager() *uploadManager {
	manager := &uploadManager{all: map[string]*uploadSession{}}
	go manager.cleanupLoop()
	return manager
}

func (m *uploadManager) cleanupLoop() {
	ticker := time.NewTicker(uploadSweepInterval)
	defer ticker.Stop()
	for range ticker.C {
		var expired []*uploadSession
		cutoff := time.Now().Add(-uploadIdleTTL)
		m.mu.Lock()
		for key, session := range m.all {
			session.mu.Lock()
			if session.last.Before(cutoff) {
				delete(m.all, key)
				expired = append(expired, session)
			}
			session.mu.Unlock()
		}
		m.mu.Unlock()
		for _, session := range expired {
			if m.abort != nil {
				ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				_ = m.abort(ctx, session)
				cancel()
			}
		}
	}
}

func uploadKey(owner, workspaceID, branch, dzuuid string) string {
	return owner + "\x00" + workspaceID + "\x00" + branch + "\x00" + dzuuid
}

func (m *uploadManager) get(key string) (*uploadSession, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	session, ok := m.all[key]
	return session, ok
}

func (m *uploadManager) put(session *uploadSession) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.all[session.key] = session
}

func (m *uploadManager) remove(key string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.all, key)
}

func (h *Handler) UploadChunk(c *gin.Context) {
	p, _, ok := principal(c)
	if !ok {
		return
	}
	if _, err := h.Service.Check(c.Request.Context(), p, c.Param("id"), "write"); err != nil {
		writeError(c, err)
		return
	}
	targetPath, err := cleanFilePath(c.Query("path"), true)
	if err != nil {
		writeUploadError(c, err)
		return
	}
	branch := c.Query("branch")
	if branch == "" {
		branch = "main"
	}
	fields, file, err := h.readUploadMultipart(c)
	if err != nil {
		writeUploadError(c, err)
		return
	}
	defer func() {
		if file != nil {
			_ = file.Close()
			_ = os.Remove(file.Name())
		}
	}()
	dzuuid := strings.TrimSpace(fields["dzuuid"])
	if dzuuid == "" || len(dzuuid) > 128 {
		writeUploadError(c, errors.New("invalid dzuuid"))
		return
	}
	chunkIndex, totalChunks, chunkSize, totalSize, offset, partSize, contentRangeTotal, err := parseUploadFields(fields, file, c.GetHeader("Content-Range"))
	if err != nil {
		writeUploadError(c, err)
		return
	}
	if contentRangeTotal != totalSize {
		writeUploadError(c, errors.New("Content-Range total does not match dztotalfilesize"))
		return
	}
	if totalSize > maxUploadFileSize {
		response.RespondWithError(c, http.StatusRequestEntityTooLarge, &response.ErrorResponse{Code: "upload_too_large", ErrorDescription: "upload exceeds maximum size"})
		return
	}
	key := uploadKey(p.UserID, c.Param("id"), branch, dzuuid)
	session, err := h.uploadSession(c.Request.Context(), p, key, c.Param("id"), branch, targetPath, dzuuid, totalSize, totalChunks, chunkSize)
	if err != nil {
		writeUploadError(c, err)
		return
	}
	handle, err := h.Service.Open(c.Request.Context(), p, c.Param("id"), workspace.OpenOptions{Branch: branch, Mode: workspace.AccessWrite})
	if err != nil {
		writeUploadError(c, err)
		return
	}
	uploader, err := handle.ResumeUpload(c.Request.Context(), session.uploadID)
	_ = handle.Close()
	if err != nil {
		h.Uploads.remove(key)
		writeUploadError(c, err)
		return
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		writeUploadError(c, err)
		return
	}
	if err := uploader.Chunk(c.Request.Context(), chunkIndex, offset, partSize, io.LimitReader(file, partSize)); err != nil {
		writeUploadError(c, err)
		return
	}
	status, err := uploader.Status(c.Request.Context())
	if err != nil {
		writeUploadError(c, err)
		return
	}
	if len(status.Missing) > 0 {
		session.mu.Lock()
		session.last = time.Now()
		session.mu.Unlock()
		response.RespondWithSuccess(c, http.StatusOK, gin.H{
			"dzuuid": dzuuid, "dzchunkindex": chunkIndex, "received": receivedBytes(status), "total": totalSize, "status": "uploading",
		})
		return
	}
	sha := strings.ToLower(strings.TrimSpace(fields["sha256"]))
	if sha == "" {
		writeUploadError(c, fmt.Errorf("sha256 is required to complete a chunked upload"))
		return
	}
	result, err := uploader.Complete(c.Request.Context(), sha)
	if err != nil {
		writeUploadError(c, err)
		return
	}
	h.Uploads.remove(key)
	response.RespondWithSuccess(c, http.StatusOK, gin.H{
		"dzuuid": dzuuid, "status": "completed", "path": result.Path, "size": result.Size,
	})
}

func (h *Handler) abortUploadSession(ctx context.Context, session *uploadSession) error {
	handle, err := h.Service.Open(ctx, workspace.Principal{UserID: session.owner}, session.workspaceID, workspace.OpenOptions{Branch: session.branch, Mode: workspace.AccessWrite})
	if err != nil {
		return err
	}
	defer handle.Close()
	uploader, err := handle.ResumeUpload(ctx, session.uploadID)
	if err != nil {
		return err
	}
	return uploader.Abort(ctx)
}

func (h *Handler) uploadSession(ctx context.Context, p workspace.Principal, key, workspaceID, branch, targetPath, dzuuid string, totalSize int64, totalChunks int, chunkSize int64) (*uploadSession, error) {
	if existing, ok := h.Uploads.get(key); ok {
		existing.mu.Lock()
		defer existing.mu.Unlock()
		if existing.totalSize != totalSize || existing.totalChunks != totalChunks || existing.chunkSize != chunkSize || existing.path != targetPath {
			return nil, &taiworkspace.ErrorResponse{Code: "UPLOAD_CONFLICT", Message: "upload metadata changed"}
		}
		existing.last = time.Now()
		return existing, nil
	}
	handle, err := h.Service.Open(ctx, p, workspaceID, workspace.OpenOptions{Branch: branch, Mode: workspace.AccessWrite})
	if err != nil {
		return nil, err
	}
	uploader, err := handle.Upload(ctx, targetPath, taiwstypes.UploadOptions{
		Size: totalSize, ChunkSize: chunkSize, ChunkCount: totalChunks, Overwrite: true,
	})
	_ = handle.Close()
	if err != nil {
		return nil, err
	}
	session := &uploadSession{
		key: key, owner: p.UserID, workspaceID: workspaceID, branch: branch, path: targetPath,
		uploadID: uploader.ID(), totalSize: totalSize, totalChunks: totalChunks, chunkSize: chunkSize, last: time.Now(),
	}
	h.Uploads.put(session)
	return session, nil
}

func receivedBytes(status *taiwstypes.UploadStatus) int64 {
	var total int64
	for _, chunk := range status.Chunks {
		if chunk.Received {
			total += chunk.Size
		}
	}
	return total
}

func (h *Handler) readUploadMultipart(c *gin.Context) (map[string]string, *os.File, error) {
	reader, err := c.Request.MultipartReader()
	if err != nil {
		return nil, nil, fmt.Errorf("invalid multipart form: %w", err)
	}
	fields := map[string]string{}
	var file *os.File
	for {
		part, err := reader.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, file, err
		}
		if part.FormName() == "file" {
			if file != nil {
				_ = part.Close()
				return nil, file, errors.New("multiple file fields")
			}
			file, err = os.CreateTemp("", "yao-upload-chunk-*")
			if err != nil {
				_ = part.Close()
				return nil, nil, err
			}
			_, err = io.Copy(file, io.LimitReader(part, maxUploadChunkSize+1))
			_ = part.Close()
			if err != nil {
				return nil, file, err
			}
			info, statErr := file.Stat()
			if statErr != nil {
				return nil, file, statErr
			}
			if info.Size() > maxUploadChunkSize {
				return nil, file, errors.New("upload chunk exceeds maximum size")
			}
			continue
		}
		value, readErr := io.ReadAll(io.LimitReader(part, 4096))
		_ = part.Close()
		if readErr != nil {
			return nil, file, readErr
		}
		fields[part.FormName()] = strings.TrimSpace(string(value))
	}
	if file == nil {
		return nil, nil, errors.New("file field is required")
	}
	return fields, file, nil
}

func parseUploadFields(fields map[string]string, file *os.File, headerContentRange string) (chunkIndex, totalChunks int, chunkSize, totalSize, offset, partSize, contentRangeTotal int64, err error) {
	indexValue, err := requiredInt(fields, "dzchunkindex")
	if err != nil {
		return
	}
	chunkIndex = int(indexValue)
	countValue, err := requiredInt(fields, "dztotalchunkcount")
	if err != nil {
		return
	}
	if countValue <= 0 || countValue > maxUploadChunkCount {
		return 0, 0, 0, 0, 0, 0, 0, errors.New("invalid dztotalchunkcount")
	}
	totalChunks = int(countValue)
	chunkSize, err = requiredInt(fields, "dzchunksize")
	if err != nil || chunkSize <= 0 || chunkSize > maxUploadChunkSize {
		return 0, 0, 0, 0, 0, 0, 0, errors.New("invalid dzchunksize")
	}
	totalSize, err = requiredInt(fields, "dztotalfilesize")
	if err != nil || totalSize <= 0 {
		return 0, 0, 0, 0, 0, 0, 0, errors.New("invalid dztotalfilesize")
	}
	offset, err = requiredInt(fields, "dzchunkbyteoffset")
	if err != nil || offset < 0 || offset != int64(chunkIndex)*chunkSize {
		return 0, 0, 0, 0, 0, 0, 0, errors.New("invalid dzchunkbyteoffset")
	}
	info, statErr := file.Stat()
	if statErr != nil {
		return 0, 0, 0, 0, 0, 0, 0, statErr
	}
	partSize = info.Size()
	if partSize <= 0 || partSize > maxUploadChunkSize || offset+partSize > totalSize {
		return 0, 0, 0, 0, 0, 0, 0, errors.New("invalid chunk size")
	}
	if chunkIndex < 0 || chunkIndex >= totalChunks {
		return 0, 0, 0, 0, 0, 0, 0, errors.New("invalid dzchunkindex")
	}
	if chunkIndex < totalChunks-1 && partSize != chunkSize {
		return 0, 0, 0, 0, 0, 0, 0, errors.New("non-final chunk size mismatch")
	}
	if chunkIndex == totalChunks-1 && partSize != totalSize-offset {
		return 0, 0, 0, 0, 0, 0, 0, errors.New("final chunk size mismatch")
	}
	contentRange := headerContentRange
	if contentRange == "" {
		contentRange = fields["content-range"]
	}
	contentRangeTotal, err = parseContentRange(contentRange, offset, offset+partSize-1)
	return
}

func requiredInt(fields map[string]string, key string) (int64, error) {
	value, ok := fields[key]
	if !ok || value == "" {
		return 0, fmt.Errorf("%s is required", key)
	}
	parsed, err := strconv.ParseInt(value, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("invalid %s", key)
	}
	return parsed, nil
}

func parseContentRange(value string, start, end int64) (int64, error) {
	value = strings.TrimSpace(value)
	if !strings.HasPrefix(value, "bytes ") {
		return 0, errors.New("Content-Range is required")
	}
	parts := strings.Split(strings.TrimPrefix(value, "bytes "), "/")
	if len(parts) != 2 {
		return 0, errors.New("invalid Content-Range")
	}
	ranges := strings.Split(parts[0], "-")
	if len(ranges) != 2 {
		return 0, errors.New("invalid Content-Range")
	}
	gotStart, err1 := strconv.ParseInt(ranges[0], 10, 64)
	gotEnd, err2 := strconv.ParseInt(ranges[1], 10, 64)
	total, err3 := strconv.ParseInt(parts[1], 10, 64)
	if err1 != nil || err2 != nil || err3 != nil || gotStart != start || gotEnd != end || total <= end {
		return 0, errors.New("Content-Range does not match chunk")
	}
	return total, nil
}

func writeUploadError(c *gin.Context, err error) {
	var taiErr *taiworkspace.ErrorResponse
	if errors.As(err, &taiErr) {
		status, code := uploadErrorStatus(taiErr.Code)
		response.RespondWithError(c, status, &response.ErrorResponse{Code: code, ErrorDescription: taiErr.Error()})
		return
	}
	switch {
	case errors.Is(err, workspace.ErrForbidden):
		response.RespondWithError(c, http.StatusForbidden, &response.ErrorResponse{Code: "workspace_forbidden", ErrorDescription: err.Error()})
	case errors.Is(err, workspace.ErrNotFound):
		response.RespondWithError(c, http.StatusNotFound, &response.ErrorResponse{Code: "workspace_not_found", ErrorDescription: err.Error()})
	default:
		response.RespondWithError(c, http.StatusBadRequest, &response.ErrorResponse{Code: "invalid_request", ErrorDescription: err.Error()})
	}
}

func uploadErrorStatus(code string) (int, string) {
	switch code {
	case "UPLOAD_NOT_FOUND", "UPLOAD_EXPIRED":
		return http.StatusNotFound, "upload_not_found"
	case "UPLOAD_IN_PROGRESS":
		return http.StatusConflict, "upload_in_progress"
	case "UPLOAD_CONFLICT", "UPLOAD_TARGET_CHANGED":
		return http.StatusConflict, "upload_conflict"
	case "UPLOAD_INCOMPLETE":
		return http.StatusUnprocessableEntity, "upload_incomplete"
	case "UPLOAD_SIZE_MISMATCH", "UPLOAD_HASH_MISMATCH":
		return http.StatusUnprocessableEntity, "upload_invalid"
	case "UPLOAD_SHA256_REQUIRED":
		return http.StatusBadRequest, "upload_sha256_required"
	case "UPLOAD_INVALID_CHUNK":
		return http.StatusBadRequest, "invalid_request"
	case "UPLOAD_COMPLETED":
		return http.StatusConflict, "upload_completed"
	default:
		return http.StatusBadGateway, "upload_runtime_error"
	}
}
