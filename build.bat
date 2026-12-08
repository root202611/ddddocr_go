@echo off
setlocal DisableDelayedExpansion
title Build OCR API

set "ROOT=%~dp0"
pushd "%ROOT%" || exit /b 1
set "GOTOOLCHAIN=go1.25.0"
set "GOSUMDB=sum.golang.org"
set "CGO_ENABLED=1"
set "GOFLAGS=-buildvcs=false -ldflags=-linkmode=internal"
if "%~1"=="" (
  go run ./cmd/releasepack -root "%ROOT%."
) else (
  go run ./cmd/releasepack -root "%ROOT%." -out "%~1"
)
set "RESULT=%ERRORLEVEL%"
popd
exit /b %RESULT%
