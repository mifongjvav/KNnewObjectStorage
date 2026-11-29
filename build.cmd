@echo off
setlocal
go build -trimpath -ldflags "-s -w -H=windowsgui" -o KNObjectStorage.exe .
if errorlevel 1 (
  echo Build failed.
  pause
  exit /b 1
)
echo Build OK: KNObjectStorage.exe
pause
