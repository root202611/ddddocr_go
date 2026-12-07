@echo off
setlocal
title Build OCR API

set "ROOT=%~dp0"
cd /d "%ROOT%"

set "OUT_DIR=%ROOT%release"
if not exist "%OUT_DIR%" mkdir "%OUT_DIR%"

go build -ldflags "-linkmode internal" -o "%OUT_DIR%\ocr_api.exe" ./cmd/server
if errorlevel 1 (
  echo [ERROR] build failed
  pause
  exit /b 1
)

copy /Y "%ROOT%common_old.onnx" "%OUT_DIR%\common_old.onnx" >nul
copy /Y "%ROOT%common_old.charset.json" "%OUT_DIR%\common_old.charset.json" >nul
copy /Y "%ROOT%onnxruntime.dll" "%OUT_DIR%\onnxruntime.dll" >nul

echo [OK] release generated at: %OUT_DIR%
dir /b "%OUT_DIR%"
pause
