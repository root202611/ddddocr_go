package document

import (
	"context"
	"encoding/json"
	"errors"
	"image"
	"time"
)

type Point [2]float64
type Box [4]Point

type Line struct {
	Text       string   `json:"text"`
	Box        *Box     `json:"box,omitempty"`
	Score      *float64 `json:"score"`
	includeBox bool
}

func (l Line) MarshalJSON() ([]byte, error) {
	if l.Box != nil || l.includeBox {
		return json.Marshal(struct {
			Text  string   `json:"text"`
			Box   *Box     `json:"box"`
			Score *float64 `json:"score"`
		}{l.Text, l.Box, l.Score})
	}
	return json.Marshal(struct {
		Text  string   `json:"text"`
		Score *float64 `json:"score"`
	}{l.Text, l.Score})
}

type Page struct {
	Page     int    `json:"page"`
	Width    int    `json:"width"`
	Height   int    `json:"height"`
	Method   string `json:"method"`
	Text     string `json:"text"`
	Lines    []Line `json:"lines"`
	markdown string
}

type Result struct {
	Text      string `json:"text"`
	Markdown  string `json:"markdown"`
	PageCount int    `json:"page_count"`
	ElapsedMS int64  `json:"elapsed_ms"`
	Pages     []Page `json:"pages"`
}

type Request struct {
	Data        []byte
	FileName    string
	ReturnBoxes bool
	MaxPages    int
	OCRMode     string
	ImageOnly   bool
}

type Limits struct {
	MaxFileBytes    int64
	MaxRequestBytes int64
	MaxImagePixels  int64
	MaxPages        int
	Concurrency     int
	Timeout         time.Duration
}

func DefaultLimits() Limits {
	return Limits{32 << 20, 48 << 20, 25000000, 20, 1, 240 * time.Second}
}

type Kind string

const (
	InvalidInput  Kind = "invalid_input"
	TooLarge      Kind = "too_large"
	Unsupported   Kind = "unsupported"
	Unprocessable Kind = "unprocessable"
	Unavailable   Kind = "unavailable"
	Busy          Kind = "busy"
	Timeout       Kind = "timeout"
	Canceled      Kind = "canceled"
	Internal      Kind = "internal"
)

type Error struct {
	Kind    Kind
	Message string
	Cause   error
}

func (e *Error) Error() string                          { return e.Message }
func (e *Error) Unwrap() error                          { return e.Cause }
func Fail(kind Kind, message string, cause error) error { return &Error{kind, message, cause} }
func KindOf(err error) Kind {
	if errors.Is(err, context.DeadlineExceeded) {
		return Timeout
	}
	if errors.Is(err, context.Canceled) {
		return Canceled
	}
	var domain *Error
	if errors.As(err, &domain) {
		return domain.Kind
	}
	return Internal
}

// Engine consumes a white-composited, EXIF-corrected image. It owns its model sessions.
type Engine interface {
	Recognize(context.Context, *image.NRGBA) ([]Line, error)
	Close() error
}
