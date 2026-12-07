package config

import "os"

type Config struct {
	Addr      string
	ModelPath string
	CharsetPath string
	ORTLib    string
}

func Load() Config {
	addr := os.Getenv("OCR_ADDR")
	if addr == "" {
		addr = ":8000"
	}

	modelPath := os.Getenv("OCR_MODEL_PATH")
	if modelPath == "" {
		modelPath = "common_old.onnx"
	}
	charsetPath := os.Getenv("OCR_CHARSET_PATH")
	if charsetPath == "" {
		charsetPath = "common_old.charset.json"
	}

	ortLib := os.Getenv("ORT_LIB_PATH")
	if ortLib == "" {
		// Keep compatibility with upstream onnxruntime_go env naming.
		ortLib = os.Getenv("ONNXRUNTIME_SHARED_LIBRARY_PATH")
	}

	return Config{
		Addr:      addr,
		ModelPath: modelPath,
		CharsetPath: charsetPath,
		ORTLib:    ortLib,
	}
}
