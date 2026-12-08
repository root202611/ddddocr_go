@{
    # Copy to ocr.config.psd1 to override only these supported values.
    # No model paths, executable commands, secrets, or environment expressions.
    OCR_ADDR = '127.0.0.1:8000'
    OCR_MAX_FILE_BYTES = 33554432
    OCR_MAX_REQUEST_BYTES = 50331648
    OCR_MAX_IMAGE_PIXELS = 25000000
    OCR_MAX_PAGES = 20
    OCR_DOCUMENT_CONCURRENCY = 1
    OCR_DOCUMENT_TIMEOUT_SECONDS = 240
    OCR_PDF_DPI = 200
    OCR_PDF_MODE = 'auto'
    OCR_MAX_TEMP_BYTES = 268435456
}
