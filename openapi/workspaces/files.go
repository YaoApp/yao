package workspaces

import (
	"errors"
	"io"
	"io/fs"
	"net/http"
	"path"
	"strings"

	"github.com/gin-gonic/gin"
	workspace "github.com/yaoapp/yao/modules/workspace"
	"github.com/yaoapp/yao/openapi/response"
)

type fileEntry struct {
	Name    string `json:"name"`
	IsDir   bool   `json:"isDir"`
	Size    int64  `json:"size,omitempty"`
	ModTime int64  `json:"modTime,omitempty"`
}

type fileStat struct {
	IsDir   bool        `json:"isDir"`
	Path    string      `json:"path"`
	Name    string      `json:"name,omitempty"`
	Size    int64       `json:"size,omitempty"`
	ModTime int64       `json:"modTime,omitempty"`
	Entries []fileEntry `json:"entries,omitempty"`
}

func (h *Handler) FileStat(c *gin.Context) {
	p, _, ok := principal(c)
	if !ok {
		return
	}
	name, err := cleanFilePath(c.Query("path"), false)
	if err != nil {
		badRequest(c, err)
		return
	}
	handle, err := h.openBranch(c, p, workspace.AccessRead)
	if err != nil {
		writeError(c, err)
		return
	}
	defer handle.Close()
	info, err := fs.Stat(handle, name)
	if err != nil {
		fileNotFound(c, err)
		return
	}
	out := fileStat{IsDir: info.IsDir(), Path: name, Name: info.Name(), Size: info.Size(), ModTime: info.ModTime().Unix()}
	if info.IsDir() {
		entries, err := fs.ReadDir(handle, name)
		if err != nil {
			writeError(c, err)
			return
		}
		for _, entry := range entries {
			item := fileEntry{Name: entry.Name(), IsDir: entry.IsDir()}
			if info, err := entry.Info(); err == nil {
				item.Size, item.ModTime = info.Size(), info.ModTime().Unix()
			}
			out.Entries = append(out.Entries, item)
		}
	}
	response.RespondWithSuccess(c, http.StatusOK, out)
}

func (h *Handler) ReadFile(c *gin.Context) {
	p, _, ok := principal(c)
	if !ok {
		return
	}
	name, err := cleanFilePath(c.Query("path"), true)
	if err != nil {
		badRequest(c, err)
		return
	}
	handle, err := h.openBranch(c, p, workspace.AccessRead)
	if err != nil {
		writeError(c, err)
		return
	}
	defer handle.Close()
	file, err := handle.Open(name)
	if err != nil {
		fileNotFound(c, err)
		return
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		writeError(c, err)
		return
	}
	if info.IsDir() {
		response.RespondWithError(c, http.StatusUnprocessableEntity, &response.ErrorResponse{Code: "invalid_request", ErrorDescription: "path is a directory"})
		return
	}
	if seeker, ok := file.(io.ReadSeeker); ok {
		http.ServeContent(c.Writer, c.Request, info.Name(), info.ModTime(), seeker)
		return
	}
	c.Header("Content-Type", "application/octet-stream")
	_, _ = io.Copy(c.Writer, file)
}

func (h *Handler) WriteFile(c *gin.Context) {
	p, _, ok := principal(c)
	if !ok {
		return
	}
	name, err := cleanFilePath(c.Query("path"), true)
	if err != nil {
		badRequest(c, err)
		return
	}
	handle, err := h.openBranch(c, p, workspace.AccessWrite)
	if err != nil {
		writeError(c, err)
		return
	}
	defer handle.Close()
	writer, err := handle.Create(name)
	if err != nil {
		writeError(c, err)
		return
	}
	if _, err := io.Copy(writer, c.Request.Body); err != nil {
		_ = writer.Close()
		writeError(c, err)
		return
	}
	if err := writer.Close(); err != nil {
		writeError(c, err)
		return
	}
	c.AbortWithStatus(http.StatusNoContent)
}

func (h *Handler) DeleteFile(c *gin.Context) {
	p, _, ok := principal(c)
	if !ok {
		return
	}
	name, err := cleanFilePath(c.Query("path"), true)
	if err != nil {
		badRequest(c, err)
		return
	}
	handle, err := h.openBranch(c, p, workspace.AccessWrite)
	if err != nil {
		writeError(c, err)
		return
	}
	defer handle.Close()
	if c.Query("recursive") == "true" {
		err = handle.RemoveAll(name)
	} else {
		err = handle.Remove(name)
	}
	if err != nil {
		writeError(c, err)
		return
	}
	c.AbortWithStatus(http.StatusNoContent)
}

func (h *Handler) Mkdir(c *gin.Context) {
	p, _, ok := principal(c)
	if !ok {
		return
	}
	var req struct {
		Path string `json:"path"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		badRequest(c, err)
		return
	}
	name, err := cleanFilePath(req.Path, true)
	if err != nil {
		badRequest(c, err)
		return
	}
	handle, err := h.openBranch(c, p, workspace.AccessWrite)
	if err != nil {
		writeError(c, err)
		return
	}
	defer handle.Close()
	if err := handle.MkdirAll(name, 0o755); err != nil {
		writeError(c, err)
		return
	}
	c.AbortWithStatus(http.StatusNoContent)
}

func (h *Handler) Rename(c *gin.Context) {
	p, _, ok := principal(c)
	if !ok {
		return
	}
	var req struct {
		From string `json:"from"`
		To   string `json:"to"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		badRequest(c, err)
		return
	}
	from, err := cleanFilePath(req.From, true)
	if err != nil {
		badRequest(c, err)
		return
	}
	to, err := cleanFilePath(req.To, true)
	if err != nil {
		badRequest(c, err)
		return
	}
	handle, err := h.openBranch(c, p, workspace.AccessWrite)
	if err != nil {
		writeError(c, err)
		return
	}
	defer handle.Close()
	if err := handle.Rename(from, to); err != nil {
		writeError(c, err)
		return
	}
	c.AbortWithStatus(http.StatusNoContent)
}

func (h *Handler) openBranch(c *gin.Context, p workspace.Principal, mode workspace.AccessMode) (*workspace.Handle, error) {
	branch := c.Query("branch")
	if branch == "" {
		branch = "main"
	}
	return h.Service.Open(c.Request.Context(), p, c.Param("id"), workspace.OpenOptions{Branch: branch, Mode: mode})
}

func cleanFilePath(value string, required bool) (string, error) {
	value = strings.TrimSpace(strings.ReplaceAll(value, "\\", "/"))
	if value == "" {
		if required {
			return "", errors.New("path is required")
		}
		return ".", nil
	}
	if strings.HasPrefix(value, "/") || strings.HasPrefix(value, "..") {
		return "", errors.New("invalid path")
	}
	cleaned := path.Clean(value)
	if cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", errors.New("invalid path")
	}
	if required && cleaned == "." {
		return "", errors.New("path is required")
	}
	return cleaned, nil
}

func fileNotFound(c *gin.Context, err error) {
	response.RespondWithError(c, http.StatusNotFound, &response.ErrorResponse{Code: "file_not_found", ErrorDescription: err.Error()})
}
