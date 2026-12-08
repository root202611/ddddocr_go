package handler

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"
	"ocr_api/internal/document"
)

const documentTaskKey = "ocr.document.task"

type documentTask struct {
	ID         string `json:"task_id"`
	Route      string `json:"route"`
	Format     string `json:"format"`
	Pages      int    `json:"pages"`
	DurationMS int64  `json:"duration_ms"`
	Status     int    `json:"status"`
	Kind       string `json:"kind"`
	Diagnostic string `json:"diagnostic,omitempty"`
	started    time.Time
}

var fallbackTaskID atomic.Uint64

func startDocumentTask(c *gin.Context) *documentTask {
	var token [16]byte
	id := ""
	if _, err := rand.Read(token[:]); err == nil {
		id = hex.EncodeToString(token[:])
	} else {
		id = fmt.Sprintf("%x-%x", time.Now().UnixNano(), fallbackTaskID.Add(1))
	}
	task := &documentTask{ID: id, Route: c.FullPath(), Format: "unknown", Kind: "success", started: time.Now()}
	c.Set(documentTaskKey, task)
	c.Header("X-Request-ID", id)
	return task
}

func (task *documentTask) finish(c *gin.Context) {
	task.DurationMS = time.Since(task.started).Milliseconds()
	task.Status = c.Writer.Status()
	encoded, _ := json.Marshal(task)
	log.Printf("document_task %s", encoded)
}

func recordDocumentFailure(c *gin.Context, err error) {
	kind := document.KindOf(err)
	diagnostic := documentDiagnostic(err)
	if value, exists := c.Get(documentTaskKey); exists {
		task := value.(*documentTask)
		task.Kind, task.Diagnostic = string(kind), diagnostic
		return
	}
	// /version has no admitted document job, but startup/runtime failures still
	// need safe internal diagnostics. Input parser causes are never included.
	log.Printf("document request failed: kind=%s cause=%q", kind, diagnostic)
}

func documentDiagnostic(err error) string {
	if kind := document.KindOf(err); kind != document.Internal && kind != document.Unavailable {
		return ""
	}
	var parts []string
	// Internal errors contain infrastructure diagnostics, not PDF stderr or OCR
	// output. Bound both depth and bytes; malformed input causes can quote input.
	for cause, depth := err, 0; cause != nil && depth < 8; cause, depth = errors.Unwrap(cause), depth+1 {
		if message := cause.Error(); message != "" {
			parts = append(parts, message[:min(len(message), 512)])
		}
	}
	message := strings.Join(parts, ": ")
	return message[:min(len(message), 1024)]
}
