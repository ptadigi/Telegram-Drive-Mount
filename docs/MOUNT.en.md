# Virtual Cloud Drive Mount Guide

[English](MOUNT.en.md) · [Tiếng Việt](MOUNT_VI.md)

Two mount modes are officially supported:

1. Native mount (production) - uses WinFsp/FUSE via cgofuse.
2. WebDAV (legacy/dev) - used when WinFsp/FUSE is not available.

## 1. Native mount via FUSE/WinFsp

### Build the agent with mount support

```powershell
# Windows
choco install winfsp -y
cd agent-go
go build -tags fuse -o td-agent.exe ./cmd/agent
```

```bash
# macOS (FUSE-T recommended)
brew tap macos-fuse-t/cask
brew install --cask fuse-t
cd agent-go
go build -tags fuse -o td-agent ./cmd/agent
```

```bash
# Linux
sudo apt-get install -y libfuse-dev pkg-config
cd agent-go
go build -tags fuse -o td-agent ./cmd/agent
```

### Mount/unmount via PWA

1. Open `Cài đặt > Ổ ảo Telegram Drive` (Settings > Telegram Drive virtual drive).
2. Choose a drive letter / mount point (default `T:` on Windows, `/Volumes/Telegram Drive` on macOS, `/tmp/telegram-drive` on Linux).
3. Click `Mount ổ ảo` (Mount virtual drive).
4. When finished, click `Unmount`.

### Mount/unmount via API

```bash
curl http://127.0.0.1:8750/v1/mount        # status
curl -X POST http://127.0.0.1:8750/v1/mount -d '{"mount_point":"T:"}' -H 'Content-Type: application/json'
curl -X DELETE http://127.0.0.1:8750/v1/mount
```

### Tray menu

When running `td-agent --tray`, the menu provides `Mount ổ ảo` / `Unmount ổ ảo` (Mount / Unmount virtual drive).

## 2. WebDAV (legacy)

The agent also exposes the endpoint:

```
http://<Agent address>:8750/webdav
```

See the legacy instructions below for mapping a drive over WebDAV. Native mount is recommended when available.

### Windows WebDAV

```powershell
net use Z: http://127.0.0.1:8750/webdav
```

Requires the `WebClient` service to be running. By default Windows limits files to 50MB over WebDAV; set the registry value `HKLM\SYSTEM\CurrentControlSet\Services\WebClient\Parameters\FileSizeLimitInBytes` to `4294967295` and restart `WebClient`.

### macOS WebDAV

```bash
mkdir -p /tmp/td-drive
mount_webdav http://127.0.0.1:8750/webdav /tmp/td-drive
```

### Linux WebDAV

```bash
sudo apt install davfs2
sudo mkdir -p /mnt/td-drive
sudo mount -t davfs http://127.0.0.1:8750/webdav /mnt/td-drive
```

## OS Recycle Bin

- When the local cache is evicted, the agent prefers moving files to the system Recycle Bin/Trash. If unavailable (CI/headless), it falls back to hard deletion.
- Files in the sync folder are never deleted automatically.

## When deploying on a VPS

- Mounting over a public domain must enable HTTPS.
- macOS requires HTTPS. Windows supports HTTP, but requires `BasicAuthLevel = 2` in the registry.
- When exposing to the internet, enable Basic Auth under `Settings > Bảo mật API` (API Security).
