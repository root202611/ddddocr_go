title ≤‚ ‘ª¨øÈ
curl -X POST "http://127.0.0.1:8000/slide_match" ^
    -F "target_file=@D:\GoP\ocr_api\captcha1.png" ^
    -F "background_file=@D:\GoP\ocr_api\original.png" ^
    -F "simple_target=true"
pause