param(
  [string]$Version = "latest",
  [string]$InstallDir = "$env:LOCALAPPDATA\XboardSingboxAdapter"
)
$ErrorActionPreference = "Stop"
[Net.ServicePointManager]::SecurityProtocol = [Net.SecurityProtocolType]::Tls12
if ($env:PROCESSOR_ARCHITECTURE -eq "ARM64" -or $env:PROCESSOR_ARCHITEW6432 -eq "ARM64") { throw "当前 Release 仅提供 Windows AMD64，暂不支持 Windows ARM64。" }
$Repo = "vchan-ui/xboard-singbox-adapter"
$Asset = "xboard-singbox-adapter-windows-amd64.zip"
$Url = if ($Version -eq "latest") { "https://github.com/$Repo/releases/latest/download/$Asset" } else { if (-not $Version.StartsWith("v")) { $Version = "v$Version" }; "https://github.com/$Repo/releases/download/$Version/$Asset" }

Write-Host "Xboard sing-box Adapter $Version - Windows x64 安装程序" -ForegroundColor Cyan
if (-not [Environment]::Is64BitOperatingSystem) { throw "仅支持 Windows 64 位系统" }
New-Item -ItemType Directory -Force -Path $InstallDir | Out-Null
$TempZip = Join-Path $env:TEMP ([guid]::NewGuid().ToString() + ".zip")
try {
  Write-Host "正在下载 $Url"
  Invoke-WebRequest -Uri $Url -OutFile $TempZip
  Expand-Archive -Path $TempZip -DestinationPath $InstallDir -Force
} finally {
  Remove-Item $TempZip -Force -ErrorAction SilentlyContinue
}
foreach ($name in @("xboard-adapter.exe", "sing-box.exe")) {
  if (-not (Test-Path (Join-Path $InstallDir $name))) { throw "安装包缺少 $name" }
}
foreach ($dir in @("state", "certs", "config")) {
  New-Item -ItemType Directory -Force -Path (Join-Path $InstallDir $dir) | Out-Null
}

$EnvFile = Join-Path $InstallDir ".env"
if (-not (Test-Path $EnvFile)) {
  $Panel = Read-Host "Xboard 面板基础地址（例如 https://panel.example.com）"
  if ($Panel -notmatch '^https?://\S+$') { throw "面板地址格式不正确" }
  $SecureToken = Read-Host "Xboard server_token（输入不回显）" -AsSecureString
  $Ptr = [Runtime.InteropServices.Marshal]::SecureStringToBSTR($SecureToken)
  try { $Token = [Runtime.InteropServices.Marshal]::PtrToStringBSTR($Ptr) } finally { [Runtime.InteropServices.Marshal]::ZeroFreeBSTR($Ptr) }
  if ([string]::IsNullOrWhiteSpace($Token)) { throw "Token 不能为空" }
  $NodeId = Read-Host "Node ID"
  if ([string]::IsNullOrWhiteSpace($NodeId)) { throw "Node ID 不能为空" }
  $NodeType = (Read-Host "节点类型 [vless/trojan/hysteria/socks/shadowsocks/vmess/tuic/anytls]").ToLowerInvariant()
  if ($NodeType -notin @("vless","trojan","hysteria","socks","shadowsocks","vmess","tuic","anytls")) { throw "不支持的节点类型" }
  $Lines = @(
    "XBOARD_BASE_URL=$Panel",
    "XBOARD_SERVER_TOKEN=$Token",
    "XBOARD_NODE_ID=$NodeId",
    "XBOARD_NODE_TYPE=$NodeType",
    "SINGBOX_BIN=$InstallDir\sing-box.exe",
    "SINGBOX_CONFIG_PATH=$InstallDir\config\config.json",
    "SINGBOX_STATS_ADDR=127.0.0.1:10085",
    "STATE_PATH=$InstallDir\state\state.json",
    "POLL_SECONDS=60",
    "WEB_ADDR=127.0.0.1:9090",
    "WEB_TLS_CERT_FILE=",
    "WEB_TLS_KEY_FILE=",
    "TLS_CERT_FILE=$InstallDir\certs\fullchain.pem",
    "TLS_KEY_FILE=$InstallDir\certs\privkey.pem"
  )
  [IO.File]::WriteAllLines($EnvFile, $Lines, [Text.UTF8Encoding]::new($false))
  $Token = $null
  $Lines = $null
  # Restrict the plaintext .env file to the current Windows identity and SYSTEM.
  $Identity = [Security.Principal.WindowsIdentity]::GetCurrent().Name
  & icacls $EnvFile /inheritance:r /grant:r "$($Identity):(R,W)" "SYSTEM:(F)" | Out-Null
  if ($LASTEXITCODE -ne 0) { throw "无法设置 .env 文件权限" }
} else {
  Write-Host "发现现有 .env，保留原配置，不覆盖。" -ForegroundColor Yellow
}

$LaunchScript = Join-Path $InstallDir "start.ps1"
$StartScript = Join-Path $InstallDir "start.bat"
$StopScript = Join-Path $InstallDir "stop.bat"
@'
$ErrorActionPreference = "Stop"
$root = Split-Path -Parent $MyInvocation.MyCommand.Path
Get-Content -LiteralPath (Join-Path $root ".env") -Encoding UTF8 | ForEach-Object {
  $line = $_.Trim()
  if (-not $line -or $line.StartsWith("#")) { return }
  $pair = $line -split "=",2
  if ($pair.Count -eq 2) { [Environment]::SetEnvironmentVariable($pair[0].Trim(),$pair[1].Trim(),"Process") }
}
$exe = Join-Path $root "xboard-adapter.exe"
$existing = Get-Process -Name "xboard-adapter" -ErrorAction SilentlyContinue
if ($existing) { Write-Host "Adapter 已运行，PID：$($existing.Id -join ', ')"; exit 0 }
$p = Start-Process -FilePath $exe -WorkingDirectory $root -PassThru -WindowStyle Minimized
Start-Sleep -Seconds 2
if ($p.HasExited) { throw "Adapter 启动失败，请检查配置和系统日志。" }
Write-Host "Adapter 已启动，PID：$($p.Id)"
Write-Host "Web UI 默认仅本机访问；远程请配置 HTTPS 与认证（详见 README）"
'@ | Set-Content -Path $LaunchScript -Encoding UTF8
@"
@echo off
powershell.exe -NoProfile -ExecutionPolicy Bypass -File "%~dp0start.ps1"
if errorlevel 1 pause
"@ | Set-Content -Path $StartScript -Encoding ASCII
@"
@echo off
powershell.exe -NoProfile -Command "try { Invoke-RestMethod -Method Post -Uri http://127.0.0.1:9090/api/stop -TimeoutSec 5 | Out-Null } catch {}"
taskkill /IM xboard-adapter.exe /T /F
"@ | Set-Content -Path $StopScript -Encoding ASCII
& $LaunchScript
Write-Host "安装完成。Web UI 默认仅本机访问；远程请配置 HTTPS 与认证。" -ForegroundColor Green
Write-Host "启动：$StartScript  停止：$StopScript"
Write-Host "TLS 节点请将证书放入 $InstallDir\certs。首次请仅使用测试节点。"
