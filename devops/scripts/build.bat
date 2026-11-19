@echo off
setlocal EnableExtensions
set "SCRIPT_DIR=%~dp0"
for %%I in ("%SCRIPT_DIR%..\..") do set "DEMO_ROOT=%%~fI"
set "BACKEND_DIR=%DEMO_ROOT%\backend\api"
set "WS_DIR=%DEMO_ROOT%\backend\ws"
set "OUTPUT_ROOT=%DEMO_ROOT%\dist"
cd /d "%BACKEND_DIR%"

set "TARGET=%~1"
if not defined TARGET set "TARGET=all"
set "TARGET_ARCH=%~2"
if not defined TARGET_ARCH set "TARGET_ARCH=amd64"
if /I "%~3"=="pack" set "PACK=1"
if /I "%~3"=="--pack" set "PACK=1"

if not defined VERSION (
  for /f "delims=" %%V in ('git describe --tags --always --dirty 2^>nul') do set "VERSION=%%V"
)
if not defined VERSION set "VERSION=dev"

if not defined COMMIT (
  for /f "delims=" %%C in ('git rev-parse --short HEAD 2^>nul') do set "COMMIT=%%C"
)
if not defined COMMIT set "COMMIT=unknown"

if not defined BUILD_TIME (
  for /f "delims=" %%T in ('powershell -NoProfile -Command "[DateTime]::UtcNow.ToString('yyyy-MM-ddTHH:mm:ssZ')"') do set "BUILD_TIME=%%T"
)

rem Version defaults to "git describe --tags --always --dirty": an exact tag when
rem HEAD is tagged, otherwise "<tag>-<commits>-g<sha>[-dirty]". Set VERSION only
rem when you need to override it (for example to reproduce a past release).
echo Version: %VERSION%
echo Commit:  %COMMIT%
echo Time:    %BUILD_TIME%

if /I "%TARGET%"=="all" (
  call :build windows amd64 || exit /b 1
  call :build linux amd64 || exit /b 1
  call :build linux arm64 || exit /b 1
  call :build darwin amd64 || exit /b 1
  call :build darwin arm64 || exit /b 1
  goto :success
)

if /I not "%TARGET%"=="windows" if /I not "%TARGET%"=="linux" if /I not "%TARGET%"=="darwin" (
  echo Unsupported target: %TARGET%
  echo Usage: build.bat [all^|windows^|linux^|darwin] [amd64^|arm64] [pack]
  exit /b 2
)

call :build "%TARGET%" "%TARGET_ARCH%" || exit /b 1

:success
echo.
echo Build completed. Output: %OUTPUT_ROOT%
exit /b 0

:build
set "BUILD_OS=%~1"
set "BUILD_ARCH=%~2"
set "EXT="
if /I "%BUILD_OS%"=="windows" set "EXT=.exe"
set "OUT_DIR=%OUTPUT_ROOT%\%BUILD_OS%-%BUILD_ARCH%"
if not exist "%OUT_DIR%" mkdir "%OUT_DIR%"

echo Building %BUILD_OS%/%BUILD_ARCH%...
set "CGO_ENABLED=0"
set "GOOS=%BUILD_OS%"
set "GOARCH=%BUILD_ARCH%"
set "API_LDFLAGS=-s -w -X github.com/kael777/agentforge/backend/api/internal/buildinfo.Version=%VERSION% -X github.com/kael777/agentforge/backend/api/internal/buildinfo.Commit=%COMMIT% -X github.com/kael777/agentforge/backend/api/internal/buildinfo.BuildTime=%BUILD_TIME%"

go build -trimpath -ldflags "%API_LDFLAGS%" -o "%OUT_DIR%\api%EXT%" ./cmd/api
if errorlevel 1 exit /b 1
go build -trimpath -ldflags "-s -w" -o "%OUT_DIR%\migrate%EXT%" ./cmd/migrate
if errorlevel 1 exit /b 1

rem The realtime service is a separate module; its binary goes to the same dir.
pushd "%WS_DIR%"
go build -trimpath -ldflags "-s -w" -o "%OUT_DIR%\ws%EXT%" ./cmd/ws
set "WS_RESULT=%errorlevel%"
popd
if not "%WS_RESULT%"=="0" exit /b 1

if not "%PACK%"=="1" exit /b 0

rem Bundle the deploy files so the archive is directly usable on a server.
if exist "%OUT_DIR%\deploy" rmdir /s /q "%OUT_DIR%\deploy"
mkdir "%OUT_DIR%\deploy"
xcopy /e /i /q "%DEMO_ROOT%\devops\env" "%OUT_DIR%\deploy\env" >nul
xcopy /e /i /q "%DEMO_ROOT%\devops\nginx" "%OUT_DIR%\deploy\nginx" >nul
xcopy /e /i /q "%DEMO_ROOT%\devops\systemd" "%OUT_DIR%\deploy\systemd" >nul

set "ARCHIVE_BASE=%OUTPUT_ROOT%\agentforge_%VERSION%_%BUILD_OS%_%BUILD_ARCH%"
rem Also emit a .sha256 next to the archive so deploy never needs a hand-copied hash.
if /I "%BUILD_OS%"=="windows" (
  powershell -NoProfile -Command "Compress-Archive -Path '%OUT_DIR%\*' -DestinationPath '%ARCHIVE_BASE%.zip' -Force"
  if errorlevel 1 exit /b 1
  powershell -NoProfile -Command "$p='%ARCHIVE_BASE%.zip'; $h=(Get-FileHash -Algorithm SHA256 -LiteralPath $p).Hash.ToLower(); Set-Content -NoNewline -Encoding ascii -LiteralPath ($p + '.sha256') -Value ($h + '  ' + (Split-Path $p -Leaf))"
  if errorlevel 1 exit /b 1
  echo Packed: %ARCHIVE_BASE%.zip
) else (
  tar -czf "%ARCHIVE_BASE%.tar.gz" -C "%OUT_DIR%" .
  if errorlevel 1 exit /b 1
  powershell -NoProfile -Command "$p='%ARCHIVE_BASE%.tar.gz'; $h=(Get-FileHash -Algorithm SHA256 -LiteralPath $p).Hash.ToLower(); Set-Content -NoNewline -Encoding ascii -LiteralPath ($p + '.sha256') -Value ($h + '  ' + (Split-Path $p -Leaf))"
  if errorlevel 1 exit /b 1
  echo Packed: %ARCHIVE_BASE%.tar.gz
)
exit /b 0
