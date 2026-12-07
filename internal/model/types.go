package model

type APIResponse struct {
	Code    int         `json:"code"`
	Message string      `json:"message"`
	Data    interface{} `json:"data"`
}

type OCRResult struct {
	Text        string    `json:"text"`
	Probability []float32 `json:"probability,omitempty"`
}
