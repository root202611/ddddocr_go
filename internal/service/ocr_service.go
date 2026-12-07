package service

import "context"

type OCRService interface {
	Recognize(ctx context.Context, imageBytes []byte, probability bool, charsets string, pngFix bool) (string, []float32, error)
	SlideMatch(ctx context.Context, targetBytes, backgroundBytes []byte, simpleTarget bool) (map[string]interface{}, error)
	Close() error
}
