# ContainerUI

A web UI for managing containers, written in Go. The UI talks to a
backend-neutral `Runtime` interface, so different container runtimes can be
plugged in. It drives the **WSL container CLI (`wslc`)**, **docker** or
**podman**, picked automatically at startup, and runs on Windows and Linux.

Features:

- **Auto-refresh**: lists, dashboards and usage figures reload every 15
  seconds. The *Auto-refresh* switch next to the user menu stops that, for
  this browser (`localStorage`); *Refresh* and the results of your own
  actions still update the page.
- **Dashboard** (refreshes every 15 s): the number of containers, images,
  volumes, networks and compose projects, and the running containers with
  their current CPU, RAM and disk I/O. On docker and podman it also shows
  **container metrics**: CPU usage, RAM usage and disk I/O (read + write) of
  the last 15 minutes as line charts, and two pie charts of the **disk
  usage**, per container (its writable layer plus the volumes and
  bind-mounted host folders only it mounts; those several containers share
  are one slice) and by category (images, containers, volumes, build cache,
  bind mounts). The six busiest containers get their own color, the rest are
  summed as *other*. The containers are monitored in the background from
  the start, so opening the dashboard shows the last 15 minutes right away:
  every minute, and every 10 s while a dashboard is open (`metrics.*`).
  Samples are kept in memory only. The disk usage is measured every hour
  and once more when the dashboard is opened; the page shows the last
  result until the new one is done. Bind-mounted host folders are measured
  like `du` (allocated space, hard links once, one file system); system
  folders (`/`, `/etc`, `/home`, `/proc`, `/run`, `/var/lib/docker`, …) are
  not measured, and the page lists such mounts. The usage is read from the
  runtime's API socket (see [Engine API](#engine-api)), which costs the
  daemon about half of `container stats` and starts no process; when the
  socket cannot be used or `runtime.api` is `off`, the CLI is used (`container stats --no-stream`, `system df`).
  Without the API, podman's per-container pie shows the writable layers
  only, as the podman CLI reports no volume sizes there.
  wslc shows no metrics yet.
- **Containers**: create (image, name, command, ports, env, volumes, labels,
  networks with aliases and fixed IPs, restart policy, pull policy), start,
  stop, restart, edit, recreate, update, delete (always `--force`), inspect.
  Every action is in the ⋮ menu of the container's row in the list, which
  offers only what fits its state (a running container has *Stop*, a
  stopped one *Start*, …); the container page shows information only.
  - A collapsible **Advanced options** section on the create form adds
    `--tty` and `--interactive` (on by default), `--rm`, `--no-healthcheck`,
    `--entrypoint`, `--workdir`, `--cpus`, `--memory`, `--hostname`,
    `--user`, `--privileged`, `--cap-add`, `--cap-drop`, `--dns`,
    `--dns-search`, `--dns-option`, `--add-host` and `--ulimit`. Empty fields
    are not passed; every value is validated server-side before it reaches
    the runtime. Options a runtime cannot set are hidden (wslc: restart
    policy, labels, entrypoint, working directory, security options, extra
    hosts and network aliases, until verified).
  - **Edit**: the menu's *Edit* item opens the create form
    filled with the container's settings (read back from `inspect`; values
    the container only inherits from its image are left out). Saving
    **recreates** the container: it is renamed and stopped, the new one is
    created (and started, if it was running) and the old one is removed.
    Volumes, also anonymous ones, are re-attached, so their data stays. If
    the new container cannot be created or started, it is removed and the
    old one is renamed back and restarted. Settings the form cannot express
    (devices, tmpfs mounts, sysctls, security options, a custom health
    check, …) are listed on the form as *will be lost* before you save.
  - **Recreate** does the same without changes, e.g. to pick up a newer
    image of a tag such as `latest`. It follows the container's pull
    policy: *always* pulls the image first (if the pull fails, the container
    is left untouched), *missing* and *never* use the local image. The
    runtimes do not record `--pull`, so ContainerUI keeps the policy chosen
    on create or edit in the label `containerui.pull`; containers without
    it (or on wslc, which has no labels) use *missing*.
  - **How to start**: *Create container* first asks how: **from scratch**
    (the empty form), **from docker inspect**, **from a docker command** or
    **from a compose file**. The imports fill the create form for review;
    nothing is created until you submit it. *Run…* on the Images page goes
    straight to the form.
  - **From a docker command**: paste a `docker run …` or `docker create …`
    command (also `podman`, `sudo`, `docker container run`; line
    continuations with `\`, `` ` `` or `^`). Its flags fill the form;
    flags the form has no field for (`--device`, `--tmpfs`, `-P`, …) are
    listed as not carried over. `run` starts the container, `create` does
    not; `--tty` and `--interactive` are only set when the command has them.
  - **From a compose file**: paste a whole compose file or just the part
    that defines the service, with or without its name or the `services:`
    key. If several services have an image, you choose one. Variables use
    their defaults (`${TAG:-1.27}`); named volumes and networks get compose's
    project prefix when the file has a top-level `name:` (else a note says
    so); relative bind mounts, `depends_on`, `env_file` and options the form
    cannot express are pointed out. A service with only `build:` is rejected.
  - **From docker inspect**: paste the output of
    `docker inspect <container>` (or `podman inspect`, or open / drop a
    saved `.json` file) to fill the form from an existing container, also
    one from another host. The input must be the inspect output of exactly
    one container; image, volume and network inspect output is rejected.
    It is meant to turn e.g. a compose service into a standalone container,
    not to clone it exactly: compose's labels are dropped and the container
    is named after its compose service. Values inherited from the image are
    left out when the image is available locally. Notes on the form point
    out compose-owned networks and volumes and settings that cannot be
    carried over; nothing is created until you submit the form. Stop or
    remove the original first if the name or published ports are the same.
  - **Image updates**: every 30 minutes (`registry.check_interval`), and
    right away with *Check for updates* on the Images page, ContainerUI asks
    the registry of every tagged local image whether the tag was rebuilt
    (its digest differs from the local image's) and which higher version
    tags of the same shape exist (`1.27.3` → `1.27.4`, `1.28.0`, `2.0.0`;
    `1.27-alpine` only sees `-alpine` tags; `latest` only gets the digest
    check). The Images page then marks those images with *update* and
    offers *Update* (pull the rebuilt tag) or *Pull 1.28* (the newest
    version) on the latest local version of the repository. A tag that was
    deleted in the registry is marked *not in registry*, and its higher
    versions are still looked up. A container whose image has a newer
    version, in the registry or already pulled (offered even when the
    registry cannot be reached), gets an *update* tag after its name; its menu offers *Update…*, which
    lets you pick one of the newer images, pulls it if needed and recreates the container with the
    same settings, like *Edit*. Public registries work anonymously; private
    ones with the logins in the runtime's auth file (`docker login` /
    `podman login` as the account ContainerUI runs as, or
    `registry.auth_file`). Credential helpers (`credsStore`, `credHelpers`)
    are not supported.
  - Containers of a **compose project** cannot be edited or updated here:
    change the image or settings in the project's compose file and deploy
    it, so compose keeps track of them.
- **Terminal**: the menu of a running container has *Connect*, which opens
  an interactive shell (`<cli> container exec -it`) in a new tab. The tab
  checks that the container has a shell (bash, else sh) and shows the
  reason if no terminal can be opened. Up to 8 terminals can
  be open at once; *Disconnect*, closing the tab or signing out ends the shell.
- **Attach** (docker and podman): the menu of every container has *Attach*,
  which opens the container's main process (`<cli> container attach`) in a
  new tab, e.g. to answer prompts of an image's first start. A stopped
  container is offered *Start and attach* (`<cli> container start --attach`),
  so no output is missed. The tab first shows the container's last 500
  lines of output (dimmed header), then the live output. Input is forwarded only if the container keeps
  STDIN open (`--interactive`). *Detach*, `ctrl-p ctrl-q` (with a TTY),
  closing the tab or signing out detach; the container keeps running.
  *Attach again* re-attaches. On the create form, *Create and attach*
  (shown while *Allocate a TTY* and *Keep STDIN open* are on) creates the
  container and starts it attached in a new tab. Attach tabs count towards
  the limit of 8 terminals.
- **Logs**: the container menu offers *Download logs* (the container's complete
  output, stdout and stderr, as `<container-name>_<YYYYMMDD-HHMMSS>.log`)
  and, for a running container, *Watch logs*, which opens a new tab that
  shows the last 100 lines and then follows the output live as plain text
  under a fixed header with the container's details.
- **Images**: pull (with live progress), tag, delete / force delete,
  *Prune images* (`image prune --all --force`: removes every image no
  container, running or stopped, uses; `--force` only skips the CLI's
  confirmation prompt). **Import** (docker, podman and wslc, see
  [Image import](#image-import)): upload an image archive, for hosts that
  cannot reach a registry
- **Volumes**: list (with the containers using each volume), create (name,
  driver — `guest`/`vhd` for wslc, `local` for docker/podman — driver options, labels), delete, prune
  (optionally including unused named volumes, `--all`) and a detail page with
  the inspect output. A volume in use by a container is never removed —
  delete the container first. **Backup and restore** (docker and podman,
  see [Volume backup and restore](#volume-backup-and-restore)): select
  volumes in the list and download them as one file, then restore them
  later, here or on another host. **Browse files** (docker and podman, see
  [Volume file browser](#volume-file-browser)): browse a volume's folders,
  edit text files, upload, download, create, rename and delete files.
- **Networks**: list (with the containers attached to each network),
  create (name, driver, and optionally subnet, gateway, IP range,
  `--internal`, `--ipv6` on docker/podman, driver options, labels), delete,
  prune, and a detail page. The detail page shows subnets, labels, options
  and the attached containers with their addresses and aliases, plus the
  inspect output. From there you can **connect** a container (optional
  aliases and fixed IPv4) or **disconnect** one. The runtime's own networks
  (`bridge`, `host`, `none`, `podman`) are marked *built-in* and cannot be
  deleted. A network with connected containers is never removed.
- **Compose** (docker and podman only, see [Compose](#compose)): lists every
  compose project on the runtime, also those started outside ContainerUI,
  with its services, containers, volumes and networks. You can create a
  project by pasting, opening or dropping a compose file (checked live as you
  type), start, stop, restart, pull, take it down, and edit it. When the
  original file is not available, it is rebuilt from the containers.
  Compose actions run in the background; follow them under System → Events.
- **Events** (System → Events): what was done through ContainerUI, by any
  user, newest first: image pulls and update checks, compose actions,
  container start, stop, restart, delete, create and recreate (edit,
  update), and image, volume and network actions, each with who did it,
  when, and its output or error; every entry starts closed, open one to see
  its output. The action you start shows as a toast in the bottom right of
  any page; a dot after *System* in the navigation shows that one is
  running. The newest 100 entries are kept, also across restarts, in
  `activity.file`. *Clear* hides the listed entries for you until the next
  action.
- **System**: one navigation item with four tabs in the top bar: *Info*,
  *System*, *Logs* and *Events*. *Info* shows the version of ContainerUI and
  the **host** it runs on: hostname, operating system (with kernel on Linux, build on
  Windows), architecture, virtualization, uptime, CPU, memory, load average
  and what matters for containers: SELinux mode, cgroup version
  and systemd version on Linux, WSL version and the Hyper-V Host Compute
  Service on Windows. The *System* tab shows the live usage: CPU, memory,
  container storage (Linux) or system drive (Windows), processes, load
  average (Linux), the disks and the top processes by CPU or memory.
- **System logs** on the Logs tab of System: the **journal** on Linux (filtered by
  unit, priority and time range: current boot, last hour/24 hours/7 days or
  all) and the **Event Log** on Windows (System, Application and the
  container related channels such as Hyper-V Compute and Containers;
  filtered by level and time range). *Watch logs* follows the log live in a
  new tab like a container log; *Download logs* saves the matching entries as
  text, on Windows also as an `.evtx` file for the Event Viewer. Every
  signed-in user can read the system logs.
- **Host errors** (Linux): ContainerUI follows the journal in the background and
  keeps its **errors** (priority err and worse) for **7 days**, on disk, so
  they can be browsed as *Host errors* on the Logs tab of System by component (the process or
  container name the journal has, or `kernel`) and text. The lines of a
  stack trace, which containers log one by one, are merged into one event;
  messages that name a level below error (`[warn ]`, `[log   ]`, `INFO:`)
  are left out. The first start
  imports the last 7 days; later starts continue where the previous one
  stopped. Opening an event
  marks it as read for every administrator (who read it and when is kept);
  the navigation (System) and the Logs tab show how many are unread. See [Events](#events).
- Login with system accounts: PAM on Linux, Windows accounts on Windows, for
  users who may use the container runtime's socket or pipe; plus optional
  accounts from the config file (Windows); served over HTTP or HTTPS
- Installed from an **rpm**, **deb** or **msi** package as a service (systemd as root,
  or a Windows service as LocalSystem), see [Install](#install)

## Requirements

- **Windows**: Windows 11 with **WSL 2.9.3 or newer** (`wsl --update`), which
  provides `wslc.exe`; or docker / podman
- **Linux** (amd64, arm64): docker or podman, and PAM (`libpam.so.0`,
  present on every standard distribution)
- Go 1.27+ to build

## Install

Releases are packages, built by the [release workflow](.github/workflows/release.yml)
for amd64 and arm64. An update is the package of the newer release,
installed the same way; the configuration is kept.

### Package repositories (Linux)

The Linux packages are also published as signed repositories on
[GitHub Pages](https://svenbeisiegel.github.io/containerui/), which keep the
five newest releases, so updates come with the system's own updates.

Ubuntu and Debian (apt):

```sh
sudo install -d -m 0755 /etc/apt/keyrings
curl -fsSL https://svenbeisiegel.github.io/containerui/containerui.gpg | sudo tee /etc/apt/keyrings/containerui.gpg >/dev/null
echo "deb [signed-by=/etc/apt/keyrings/containerui.gpg] https://svenbeisiegel.github.io/containerui/deb stable main" | sudo tee /etc/apt/sources.list.d/containerui.list
sudo apt update && sudo apt install containerui
```

openSUSE and SLES (zypper):

```sh
sudo zypper addrepo https://svenbeisiegel.github.io/containerui/rpm/containerui.repo
sudo zypper refresh && sudo zypper install containerui
```

Fedora, RHEL and Rocky Linux (dnf; `dnf config-manager --add-repo` on dnf 4):

```sh
sudo dnf config-manager addrepo --from-repofile=https://svenbeisiegel.github.io/containerui/rpm/containerui.repo
sudo dnf install containerui
```

### Linux (rpm)

```sh
sudo dnf install ./containerui-<version>-1.x86_64.rpm
```

| What | Where |
|---|---|
| Binary | `/usr/bin/containerui` |
| Service | `containerui.service` (`/usr/lib/systemd/system`), runs as **root**, enabled and started on install, restarted on upgrade |
| Data folder | `/var/lib/containerui` (root, 0750): everything but the binary |
| Configuration | `/var/lib/containerui/config.yaml` (0600), the default written on the first install; no file of the package, so an upgrade or a removal never touches it. The self-signed certificate and the activity history (`activity.json`) are generated next to it |
| Compose projects | `/var/lib/containerui/compose` |
| Error events | `/var/lib/containerui/events`, see [Events](#events) |
| Log | the journal: `journalctl -u containerui` (`/var/lib/containerui/logs` is reserved for log files) |

Upgrading from a package before 0.14, which kept the configuration in
`/etc/containerui`, moves `config.yaml`, the certificate and key and any
other file of that folder to `/var/lib/containerui` and removes the empty
`/etc/containerui`. Absolute paths in the old file (`compose_dir:
/var/lib/containerui/compose`) keep working.

The service listens on `0.0.0.0:8443`, so other machines can reach it; set
`server.listen` to `127.0.0.1:8443` and `systemctl restart containerui` to
allow local access only. Users sign in with their system account if they may use the
docker or podman socket, see [Linux sign-in](#linux-sign-in). `dnf remove
containerui` stops and removes the service and keeps `/var/lib/containerui`.

### Linux (deb)

```sh
sudo apt install ./containerui_<version>-1_amd64.deb
```

The deb installs the same files and service as the rpm and handles the
configuration the same way: written on the first install, moved over from
`/etc/containerui` on an upgrade, and kept by `apt remove` and `apt purge`
alike (delete `/var/lib/containerui` to remove it).

### Windows (msi)

```powershell
msiexec /i containerui-<version>-x64.msi              # with the setup dialogs
msiexec /i containerui-<version>-x64.msi /qn FIREWALL=0  # quietly, firewall left closed
```

| What | Where |
|---|---|
| Binary | `C:\Program Files\ContainerUI\containerui.exe` |
| Service | `ContainerUI`, runs as **LocalSystem**, starts with Windows, restarted after a crash |
| Data folder | `C:\ProgramData\ContainerUI` (SYSTEM and Administrators only): everything but the binary, kept by an uninstall |
| Configuration | `C:\ProgramData\ContainerUI\config.yaml`, the default copied there on the first install and never overwritten by an update; the self-signed certificate and `activity.json` are generated next to it |
| Compose projects | `C:\ProgramData\ContainerUI\compose` |
| Log | `C:\ProgramData\ContainerUI\logs\containerui.log` (rotated by size) |
| Events | `C:\ProgramData\ContainerUI\events` (unused: events come from the Linux journal) |

The msi allows `containerui.exe` through the Windows firewall, so other
machines can reach the service on `0.0.0.0:8443`. With `FIREWALL=0` nothing is
opened and only the local machine can reach it.
Users sign in with their Windows account, see [Windows sign-in](#windows-sign-in).

The service sees the **Docker** engine (Docker Desktop or Docker Engine,
through `\\.\pipe\docker_engine`). wslc sessions and podman machines belong
to the user who started them, so a LocalSystem service does not see them; in
service mode `auto` skips wslc. For wslc, run ContainerUI as that user
instead (see [wslc sessions are per user](#important-wslc-sessions-are-per-user)).

## Build

```powershell
.\build.ps1     # bin\containerui.exe and bin\containerui-linux-amd64
```

The Linux binary is cross-compiled without cgo (`CGO_ENABLED=0`): PAM is
loaded at runtime with [purego](https://github.com/ebitengine/purego), so no
C toolchain is needed. Manually:

```powershell
$env:GOOS='linux'; $env:GOARCH='amd64'; $env:CGO_ENABLED='0'; go build -o bin/containerui-linux-amd64 ./cmd/containerui
```

`build.ps1` stamps the version from [VERSION](VERSION) plus a timestamp
(`containerui version`). The packages are built on Linux with the
[Makefile](Makefile), the msi then on Windows with the WiX Toolset 5:

```sh
make packages VERSION=1.0.0   # dist/*.rpm, dist/*.deb (nfpm) and build/pkg/* (msi inputs)
```

```powershell
dotnet tool install --global wix --version 5.0.2
wix extension add --global WixToolset.Util.wixext/5.0.2
wix extension add --global WixToolset.Firewall.wixext/5.0.2
wix extension add --global WixToolset.UI.wixext/5.0.2
wix build packaging/windows/containerui.wxs -arch x64 -ext WixToolset.Util.wixext -ext WixToolset.Firewall.wixext -ext WixToolset.UI.wixext `
  -d Version=1.0.0 -d Bin=build\pkg\containerui_windows_amd64.exe -d Config=build\pkg\config.windows.yaml `
  -d License=LICENSE -d Notices=THIRD_PARTY_NOTICES.md -o dist\containerui-1.0.0-x64.msi
```

A release is made by running the **Release** workflow with a version: it
commits `VERSION`, tests, builds the rpm, deb and msi files for amd64 and
arm64, publishes them with checksums as a GitHub release, and rebuilds the
package repositories on GitHub Pages from the five newest releases. It needs
the `PACKAGE_SIGNING_KEY` secret (an armored PGP private key, `-----BEGIN PGP
PRIVATE KEY BLOCK-----`), `PACKAGE_SIGNING_PASSPHRASE` if the key has one,
and Pages set to deploy from GitHub Actions. The rpms are signed with the
key, and so are the repositories' metadata. The **Test** workflow installs,
upgrades and removes the rpm in Rocky Linux 10, the deb in Ubuntu 26.04 and
the msi on Windows on every push.

## Quick start

```powershell
.\bin\containerui.exe
```

No config file is needed. Without `-config`, ContainerUI uses `config.yaml`
next to the executable (for the rpm, deb and msi builds: in their data
folder, `/var/lib/containerui` or `C:\ProgramData\ContainerUI`) and, if it
does not exist, writes the default configuration there (every setting
commented). Missing settings always use
the built-in defaults.

- **Windows**: users sign in with their Windows account, see
  [Windows sign-in](#windows-sign-in). With `server.system_accounts: false`
  and no users in the config, ContainerUI asks on the console for a username
  and password on the first start and adds the account (bcrypt hash) to
  `config.yaml`.
- **Linux**: users sign in with their system account, see
  [Linux sign-in](#linux-sign-in).

Then open <https://localhost:8443/>. With `self_signed: true` the browser
warns about the certificate on first visit. Generated certificates are stored
next to the config file.

To try the UI without a container runtime, use `-driver fake` (in-memory
demo data).

## Configuration

The default file is [internal/config/default.yaml](internal/config/default.yaml)
(embedded in the binary). Settings:

| Key | Default | Meaning |
|---|---|---|
| `server.listen` | `0.0.0.0:8443` | Listen address |
| `server.tls.enabled` | `true` | Serve HTTPS |
| `server.tls.self_signed` | `true` (unless `cert_file`/`key_file` are set) | Generate and reuse a self-signed certificate |
| `server.tls.cert_file`/`key_file` | — | Your own certificate (PEM) |
| `server.session_idle_timeout` | `30m` | Log out after inactivity |
| `server.session_absolute_timeout` | `12h` | Maximum session lifetime |
| `server.pam_service` | `login` | Linux: PAM service for sign-in (`/etc/pam.d/<name>`) |
| `server.system_accounts` | `true` | Windows: Windows accounts may sign in, see [Windows sign-in](#windows-sign-in) |
| `server.mfa` | `optional` | Two-factor sign-in: `off`, `optional` or `required`, see [Two-factor sign-in](#two-factor-sign-in) |
| `server.mfa_file` | `""` | File with the authenticator secrets; empty = `mfa.json` next to `activity.json` |
| `runtime.driver` | `auto` | `auto`, `wslc`, `docker`, `podman` or `fake` |
| `runtime.path` | — | Path to the CLI (empty = `wslc.exe` / `docker` / `podman` on `PATH`) |
| `runtime.session` | — | wslc session to use (empty = default; wslc only) |
| `runtime.socket` | — | docker/podman: the daemon's socket (`/path` or `unix:///path`; Windows: `npipe:////./pipe/name`). Used by the CLI (`DOCKER_HOST` / `CONTAINER_HOST`), the Engine API access (Unix sockets only, see [Engine API](#engine-api)) and the Linux sign-in check. Empty = `$DOCKER_HOST`, then the runtime's default |
| `runtime.api` | `auto` | docker/podman: `auto` reads lists, inspect, logs, pulls, terminals and resource usage through the Engine API on the socket where it can be used, the rest through the CLI; `off` uses the CLI for everything. See [Engine API](#engine-api) |
| `runtime.command_timeout` | `30s` | Timeout for regular commands |
| `runtime.pull_timeout` | `30m` | Timeout for pulls and container create |
| `runtime.compose_path` | — | A standalone compose binary (`docker-compose`, `podman-compose`); empty = detect, see [Compose](#compose) |
| `runtime.compose_timeout` | `30m` | Timeout for compose up/down/pull/start/stop |
| `runtime.compose_dir` | `compose` | Folder for the compose files deployed through the UI (relative to the config file) |
| `runtime.image_upload_dir` | `""` | Folder where uploaded image archives wait until they are imported (relative to the config file), see [Image import](#image-import); empty = `image-uploads` next to `runtime.compose_dir` |
| `registry.check_updates` | `true` | Check registries for newer images, see *Image updates* above |
| `registry.check_interval` | `30m` | How often all local images are checked (at least `1m`) |
| `registry.timeout` | `10s` | Timeout per registry request |
| `registry.auth_file` | — | docker `config.json` or podman `auth.json` with registry logins (relative to the config file); empty = `$REGISTRY_AUTH_FILE`, `$XDG_RUNTIME_DIR/containers/auth.json`, `~/.config/containers/auth.json`, `~/.docker/config.json` |
| `registry.insecure_registries` | `[]` | Registries (`host:port`) reached over plain HTTP |
| `metrics.interval` | `1m` | How often CPU, RAM and disk I/O are sampled in the background (at least `10s`) |
| `metrics.dashboard_interval` | `10s` | Sampling interval while a dashboard is open (at least `2s`, at most `metrics.interval`) |
| `metrics.disk_interval` | `1h` | How often the disk usage is measured (at least `5m`); opening the dashboard measures it once more |
| `events.dir` | `events` | Linux: folder for the journal's error events and their read state (relative to the config file), see [Events](#events) |
| `activity.file` | `""` | File that keeps the newest 100 entries of the activity side bar across restarts (relative to the config file); empty = `activity.json` in the folder that holds `runtime.compose_dir` (the data folder `/var/lib/containerui` or `C:\ProgramData\ContainerUI` for the packages) |
| `users[]` | — | Windows: additional accounts, `username` plus `password_hash` (bcrypt) or `password` (plaintext, warns). Ignored on Linux |

Configs using the earlier `runtime.wslc:` block (`path`, `session`,
timeouts) still load; they select the wslc driver.

## Container runtimes

With `driver: auto` ContainerUI uses the first installed CLI that answers a
version call: on Windows `wslc`, then `docker`, then `podman`; on Linux
`docker`, then `podman`. If none answers, it takes the first one installed
and the UI shows errors until it is reachable. The startup log names the
selected driver and binary; `-driver` overrides the choice.

All three accept the same commands and flags. The driver handles where they
differ:

| | wslc | docker | podman |
|---|---|---|---|
| Version check | `wslc version` | `docker version` (asks the daemon) | `podman version` |
| List output | NDJSON | NDJSON (same fields) | JSON arrays with podman's own fields |
| Errors | stable `WSLC_E_*` codes in localized text | English messages | English messages |
| Volume drivers | `guest`, `vhd` | `local` | `local` |
| Volume prune | anonymous only, or all with `--all` | same | always all unused volumes (no `--all`) |
| Network drivers | `bridge` | `bridge`, `macvlan`, `ipvlan`, `overlay` | `bridge`, `macvlan`, `ipvlan` |
| IPv6 networks | — | `--ipv6` | `--ipv6` |
| Container alias on connect | `--network-alias` | `--alias` | `--alias` |
| Attach to a container | — (not verified yet) | yes | yes |
| Image import | `image load --input` (not verified yet) | `image load` | `image load` |
| `--session` | yes | — | — |

## Image import

For hosts without access to a registry: **Images → Import** takes an image
archive that was written on another machine, shows which images are in it,
and loads the ones you choose. For each image you pick the platform (the
engine's own is preselected) and the tags it gets; an image that has no
build for the engine's platform starts unticked. A tag that already exists
moves to the imported image. The import runs in the background and reports
in the activity side bar.

| Archive | Written by |
|---|---|
| docker archive (`manifest.json`) | `docker save`, `podman save`, `skopeo copy … docker-archive:`, `crane pull`, the image bundles of k3s and RKE2 |
| OCI layout (`oci-layout`, `index.json`) | `docker save` 25 and later, `podman save --format oci-archive`, `skopeo copy … oci-archive:`, `buildah push … oci-archive:`, `ctr images export`, `nerdctl save`, a tarred `crane pull --format oci` |

Archives may hold several images and platforms, and may be plain or
compressed with gzip, zstd, xz or bzip2; the content decides, not the file
name. On the machine with access, for example:

```bash
docker save alpine:3.22 busybox:stable | gzip > images.tar.gz
```

Not images, and refused with an explanation: the file system of a container
(`docker export`), zip files, SIF and squashfs images, `skopeo` `dir:`
copies and archives from Docker before 1.10. Signatures and attestations
are skipped, as the engines do not load them.

The file is uploaded in pieces of 8 MiB, so a dropped connection only
repeats a piece, and smaller ones behind a proxy with a lower limit (down to
1 MiB). It waits in `runtime.image_upload_dir`, only for the user who
uploaded it, until it is imported or discarded, at most 24 hours. While an
archive is unpacked, that folder briefly needs about twice its size, more if
it is compressed.

Importing `busybox:stable` this way also makes
[volume backup](#volume-backup-and-restore) and the
[file browser](#volume-file-browser) work offline, as both run in that image.

With `runtime.driver: kubernetes` there is no import. On wslc it is not
verified yet.

## Volume backup and restore

On docker and podman the volume list has checkboxes and a **Backup** menu.
Select one or more volumes, choose the compression — **zstd** (`.tar.zst`,
the default) or **none** (`.tar`) — and *Download backup*: the browser
receives one file with the content of every selected volume and how each
was created. The row menu and the detail page offer *Backup* for a single
volume (zstd).

Volumes used by running containers (databases in particular) can change
while they are read. *Stop the containers using these volumes during the
backup* stops them first and starts them again afterwards, also when the
download is aborted.

To restore, choose **Create volume → From backup** and upload a backup
file. It is checked
completely, then you choose which of its volumes to restore, under which
name, and what happens when that volume exists: *Skip* (the default),
*Replace its content* (empty it first) or *Merge into its content*
(overwrite files of the same name, keep the others). Missing volumes are
created with the driver, driver options and labels they had; when this
runtime lacks the driver, with its default driver and without options. The
restore runs in the background and reports in the activity side bar. An
uploaded file waits in `runtime.volume_upload_dir` (only for the user who
uploaded it) until it is restored or discarded, at most 24 hours.

The volume's content is read and written by a short-lived helper container
(`runtime.volume_helper_image`, default `docker.io/library/busybox:stable`,
pulled when missing) that mounts the volume, runs `tar` and has no network
and no log. Owners are kept as numeric uid/gid, together with permissions,
symbolic and hard links; extended attributes and ACLs are not.

The file is a tar stream (zstd-compressed or not) that standard tools can
read, e.g. `zstd -dc file.tar.zst | tar -tv`:

```text
manifest.json              format, version, creation time, host, runtime and
                           per volume: name, driver, options, labels, scope,
                           mountpoint and the containers that used it
volumes/<name>/...         the content of volume <name>, one volume after the other
```


## Volume file browser

On docker and podman, *Browse files* in a volume's row menu (or on its
detail page) lists the volume's folders with size, permissions
(`-rw-r--r--`, octal on hover), numeric owner `uid:gid` and modification
time. Symbolic links are shown with their target and not followed. From
the toolbar you create an empty file (opened in the editor) or a folder, and
**upload** files; the row menu edits, downloads, renames or deletes an
entry (a folder with all its content, after a confirmation).

The **editor** is [Ace](https://ace.c9.io) 1.45.2 (BSD-3-Clause, vendored
in `internal/web/static/vendor/ace/` with the modes for common config and
source files), with syntax colouring by file name, search (Ctrl+F) and
Ctrl+S / ⌘S to save. A file is saved in the encoding it was read in (UTF-8,
or UTF-16 with a byte order mark), with its byte order mark and line
endings. Files up to 10 MiB that are valid text can be edited; other files
are shown read only. Saving is refused when the file changed since it was
opened (its modification time differs), and the editor asks before
overwriting the other change.

**Owners and permissions are kept.** A saved or replaced file is written to
a temporary file in the same folder, given the old file's uid, gid and mode
(including setuid, setgid and sticky bits) and then renamed over it, so a
container never reads a half-written file. When the upload or save arrives
incomplete, the file stays as it was. New files and folders belong to the
owner of the folder they are created in, with mode 644 and 755. An upload
only replaces an existing file with *Replace files that exist*.

Each action runs the same short-lived helper container as backup and
restore (`runtime.volume_helper_image`, no network, no log, label
`containerui.helper=volume-files`), with the volume mounted read only for
listing and reading. Paths are passed to it as arguments, never as part of
its script, and every path is resolved inside the helper: a link that
leads out of the volume is refused. Changes take effect at once, also for
running containers that use the volume.

## Compose

The Compose section uses the runtime's **native compose tool**. ContainerUI
does not interpret compose files itself. At startup the driver tries, in
order:

- docker: `docker compose` (plugin), then `docker-compose` on `PATH`
- podman: `podman compose`, then `podman-compose` on `PATH`

The first one whose `version` call succeeds is used. Set
`runtime.compose_path` to use a particular binary instead. Docker Compose v1
is not supported. **wslc has no compose**, so with wslc, or when no tool is
found, the Compose menu and its pages are hidden.

- **Projects** are found by the labels compose puts on everything it creates
  (`com.docker.compose.project`, `.service`, `.container-number`, …). The list
  therefore also shows projects deployed from the command line or by other
  tools. Containers of a project carry a project tag in the container list.
- **Create**: paste a compose file, open it with *Open file…* or drop it onto
  the editor. Every change is checked on the server:
  - YAML syntax, with the line number;
  - top-level keys;
  - each service has `image` or `build`;
  - lists and mappings have the right shape;
  - references to undefined services, networks and volumes.

  *Check* also runs the compose tool's own validation (`config`).
  The project name comes from the form or the file's `name:`.
- **Stored files**: a deployed file is saved as
  `<compose_dir>/<project>/compose.yaml` and deployed with
  `compose -p <project> -f <that file> up --detach --remove-orphans`. That
  folder is the project directory, so relative paths (bind mounts,
  `env_file`, `.env`) resolve inside it; put such files there. Operations run
  as background jobs with their output shown live. Only one runs per project
  at a time.
- **Edit / update**: the editor is filled from the first of these that
  exists:
  1. the stored file;
  2. the file named in the `config_files` label, if it is readable on this
     host;
  3. a file **rebuilt from the containers**.

  Applying stores the file and runs `up` again, which recreates only
  services whose configuration changed and removes services that were
  dropped.
- **Rebuilding** uses container and image inspect data:
  - image, command and entrypoint (only where they differ from the image);
  - environment (minus the image's own);
  - ports, volumes (named volumes mapped back to their compose names, others
    marked `external`) and networks;
  - `depends_on`, restart policy, healthcheck, labels, resources and replicas.

  What the runtime does not record is lost: build contexts, `env_file`,
  profiles, variables, comments, secrets and configs. Review the result
  before applying it.
- **Actions** without a stored file address the project by name
  (`compose -p <project> start|stop|restart|down`). Pull needs the file.
  *Down* keeps volumes unless *Also remove the project's volumes* is
  checked. A stored but undeployed project can be deployed again or its
  file deleted.

## Linux sign-in

On Linux there is no user list: people sign in with their **system account**.
A sign-in succeeds when

1. PAM accepts the password (service `server.pam_service`, default `login`,
   including account checks such as expiry), **and**
2. the account may use the container runtime, i.e. it could connect to the
   runtime's socket itself: it is root, owns the socket, or is in the
   socket's group with read/write permission (for docker usually the
   `docker` group; the socket is `runtime.socket` if set, else
   `$DOCKER_HOST` or `/var/run/docker.sock`, for rootful podman
   `/run/podman/podman.sock`). For a runtime without a
   socket (rootless podman) only root and the account ContainerUI runs as
   may sign in.

Run ContainerUI as **root** (the rpm's systemd service does): PAM can only
check other users' passwords with root rights. Users listed in the config are
ignored (with a warning). Every signed-in user works with the runtime as
ContainerUI does (as root), which is what access to the docker socket grants
anyway.

## Windows sign-in

On Windows people sign in with their **Windows account** (`user`,
`DOMAIN\user` or `user@domain`) unless `server.system_accounts` is `false`;
accounts listed under `users` in the config sign in as well. A Windows
sign-in succeeds when

1. Windows accepts the password (a network logon, `LogonUser`), **and**
2. the account may use the container runtime: the security descriptor of its
   named pipe grants it read/write (Docker: `\\.\pipe\docker_engine` or the
   `npipe://` in `DOCKER_HOST`, open to `docker-users` and Administrators).
   If the pipe cannot be read (runtime stopped), membership in Administrators
   or `docker-users` decides. Administrators whose network logon UAC filters
   are checked with their full token. For wslc, which has no pipe, only
   Administrators and the account ContainerUI runs as may sign in.

## Two-factor sign-in

After the password (of a Linux or Windows system account or a config user)
ContainerUI can ask for a six-digit code from an authenticator app (TOTP,
RFC 6238: Google or Microsoft Authenticator, 1Password, Aegis, …). The
system-account sign-in itself is unchanged; the code is an extra step that
ContainerUI checks, not PAM.

`server.mfa` sets the policy:

| Value | Effect |
|---|---|
| `off` | Never asked; the Account page shows nothing to set up. |
| `optional` (default) | Each user can turn it on under **Account** (click the username in the header): scan the QR code, confirm with a code. |
| `required` | Every user must. Those who have not set it up yet do so right after the password, before they get a session. It cannot be turned off on the Account page. |

Setting it up shows ten **recovery codes** once; each signs in once in place
of an app code. New ones can be made on the Account page, which needs a
current app code, as turning it off does. The second factor belongs to the
account, not to how the name was typed: the Linux user name as the user
database spells it, the Windows account SID (so `alice`, `CORP\alice` and
`alice@corp.example` are one account), or the config user name.

The secrets are kept in `mfa.json` in the data folder, next to
`activity.json` (`server.mfa_file` to change it). The file is only readable
by its owner. Include it in backups: without it everybody signs in with the
password alone, or must set up an app again where `required`. If the file
cannot be read, sign-in is refused rather than letting people in without
their second factor.

A user who lost their device is reset by an administrator on the server:

```bash
sudo containerui mfa-reset alice
```

(`-config` as for `serve`; on Windows the username they sign in with or the
account SID). It takes effect at once, also in a running server.

## Important: wslc sessions are per user

wslc keeps one session per Windows user and per elevation level. ContainerUI
only sees the containers of the account it runs under. Run it as the same,
**non-elevated** user who uses `wslc` on the command line, not as a
LocalSystem service and not from an elevated prompt (unless that is where
your containers live). The msi's service therefore uses Docker; started as a
service, `driver: auto` does not consider wslc.

### Cold starts

wslc stops its session after roughly 25–30 seconds without commands, and the
next command then takes 2–3 seconds while it starts again. ContainerUI hides
this where it can:

- At startup it loads all dashboard data once ("warming up container
  runtime" … "container runtime ready") before it starts listening.
- Opening the sign-in page starts a background warm-up, and the page keeps
  the session alive (one cheap list call every 15 s, for at most 10 minutes)
  while the user types. Warm-ups run at most once every 10 seconds.
- While any page of the UI is open, a silent request every 5 seconds keeps the
  session warm (at most one container list call every 10 s). It also runs with
  auto-refresh switched off.

The VM is never kept running when nobody has the UI open.

## Appearance

The UI follows the Mitel brand palette (Dark Blue `#15325f`, Mid Blue
`#0073d0`, Light Blue `#00a1e0`, with Yellow/Purple accents) and has a light
and a dark theme. It starts in the browser's/system's preference; the toggle
in the top bar (or top-right corner of the sign-in page) switches theme and
remembers the choice in the browser (`localStorage`).

Headings use **Museo Sans** if it is installed on the viewer's machine; the
font is licensed and therefore not bundled. The fallback is Arial, the brand's
official alternative.

**Favicon:** none is shipped. Put an official Mitel icon from the brand portal
into `internal/web/static/` as `favicon.svg`, `favicon.png` or `favicon.ico`
(first match wins) and rebuild; it is embedded and linked automatically.

### Engine API

For docker and podman, ContainerUI talks to the daemon's Engine API on its
Unix socket for the calls that are made often or run long, and runs the CLI
for the rest. The socket is `runtime.socket`, else `$DOCKER_HOST` /
`$CONTAINER_HOST`, the default socket (`/var/run/docker.sock`, rootful
podman `/run/podman/podman.sock`) or the one the CLI itself uses (docker's
current context, podman's remote socket). Rootless podman serves it only
with `systemctl --user enable --now podman.socket`.

| Through the API | Through the CLI |
|---|---|
| version, container/image/volume/network lists | create, edit, recreate, update |
| inspect (docker; podman's CLI prints its own format, which the UI reads) | start, stop, restart, remove, rename |
| logs (download and live view) | volume and network create, remove, prune, connect |
| image pulls (logins from the auth files, see `registry.auth_file`) | image remove, tag, prune |
| terminals (`exec`), attaching to containers with a TTY | compose, volume backup/restore and the file browser (helper container) |
| resource usage (stats, disk usage) | attaching to containers without a TTY (the CLI's pseudo terminal supplies line editing and echo) |

A pull from a registry whose login is kept by a credential helper
(`credsStore`, `credHelpers`) uses the CLI, which asks the helper.

While the socket cannot be reached, everything uses the CLI and the API is
tried again after 5 minutes; the log says which one is in use. A read is
repeated on the CLI whenever the daemon did not answer; a change only when
the request never reached the daemon, so nothing is applied twice. Errors
the daemon answers with (a missing container, ...) are reported as they
are. `runtime.api: off` uses the CLI for everything. wslc has no socket and
always uses its CLI, as does docker on Windows (named pipe).

## Architecture

```
cmd/containerui        entry point: serve, hash-password, mfa-reset, first-start user setup
internal/config        defaults, embedded default.yaml, loading, validation, AddUser
internal/runtime       Runtime interface, domain types, validation, driver registry, Composer,
                       inspect → create options and recreating a container
  cli/                 driver for wslc, docker and podman (--format json), auto-detection
  dockerapi/           Engine API client; wraps the docker/podman CLI driver (see Engine API)
  fake/                in-memory driver for tests and demos
internal/auth          bcrypt users, Linux PAM sign-in, sessions, CSRF, login throttling
internal/compose       compose file checks, stored files, grouping by labels, rebuilding a file
internal/imagearchive  reading uploaded image archives, writing one image for the engine
internal/jobs          background jobs (image pulls, compose operations, recreates) with progress
internal/registry      registry API client: digests, tags, auth-file logins, update check
internal/updates       background update check of all local images and the containers using them
internal/web           HTTP server, handlers, html/template + htmx (embedded)
internal/tlsutil       self-signed certificate generation
```

### Why the wslc CLI instead of `wslcsdk.dll`

The WSL container C SDK (`wslcsdk.dll`, NuGet `Microsoft.WSL.Containers`)
currently has three gaps:

- no functions to list containers, volumes or networks
- no restart
- no way to attach to the CLI's default session; SDK sessions are separate,
  see [microsoft/WSL#40966](https://github.com/microsoft/WSL/issues/40966)
  and [microsoft/WSL#40990](https://github.com/microsoft/WSL/issues/40990)

The CLI covers all features and emits JSON (`--format json`). Its
human-readable messages are localized, so the driver only parses JSON and the
stable `WSLC_E_*` / `ERROR_*` error codes. Once the SDK closes these gaps, an
SDK driver can be added behind the same interface.

### Terminal

The browser runs [xterm.js](https://xtermjs.org/) 5.5 (MIT, vendored in
`internal/web/static/vendor/xterm/`); `terminal.js` sizes it to the window. It talks to
`/containers/{id}/terminal/ws` over a WebSocket: binary messages carry raw
terminal bytes, text messages carry JSON control messages (`resize` from the
browser, `exit` / `error` from the server).

With the [Engine API](#engine-api) the server creates an exec with a TTY
and starts it on a hijacked connection of the socket, which carries the
raw terminal bytes; resizing is an API call. Through the CLI, which only
allocates a TTY when its own stdio is a terminal, the server starts `<cli> container exec --interactive --tty` on a pseudo terminal
(ConPTY on Windows, a Unix PTY on Linux, via `github.com/aymanbagabas/go-pty`)
and pipes it to the socket. The CLI does not stop the process it started
when it exits, so every terminal
gets a random `CONTAINERUI_TERMINAL` environment tag, and closing a terminal
sends SIGHUP (then SIGKILL) to all container processes carrying that tag
(the daemon does not end an exec when its connection closes either).
This needs `tr` and `grep` in the container, which every image with a shell
has in practice.

Attaching (`/containers/{id}/attach/ws`) uses the same page script and
protocol, plus a `detached` control message. With the Engine API and a
container with a TTY, the server attaches on a hijacked connection with
the detach keys `ctrl-p,ctrl-q` (starting the container after attaching
for *Start and attach*) and types them to detach. Otherwise it runs
`<cli> container attach` (or `container start --attach [--interactive]` for
a stopped container) with `--sig-proxy=false --detach-keys ctrl-p,ctrl-q` on
a pseudo terminal. To detach it types the detach keys (with a TTY and STDIN)
and then hangs up the pseudo terminal; `--sig-proxy=false` keeps that hangup
away from the container's process. When the CLI ends, the server checks
whether the container still runs to tell a detach from a stopped container.

### Logs

Both log features read the container's output with stdout and stderr
merged in arrival order: through the Engine API (`/containers/{id}/logs`)
where it can be used, else with `<cli> container logs`. The download (`/containers/{id}/logs/download`) streams the
output straight into the response. The live view
(`/containers/{id}/logs/watch`) is a small standalone page whose script reads
`/containers/{id}/logs/stream`, a Server-Sent Events stream of
`<cli> container logs --follow --tail 100` (`?tail=N` overrides, 0 = all).
Each event carries one or more lines as `data:` fields; a final `end` event
says why the stream stopped (container stopped, error, session ended). The
page does not use the browser's automatic SSE reconnect, which would replay
the initial lines; it offers a *Reconnect* button instead and keeps at most
20,000 lines.

### System logs

`internal/hostlog` reads the host's log. On Linux it runs `journalctl
--no-pager --output=short-iso` with `--unit`, `--priority` and `--boot` or
`--since=-<range>`, plus `--follow --lines=100` for the live view. On Windows
it runs `wevtutil qe <channel> /f:RenderedXml /uni:true` with an XPath filter
on level and age and turns each event into one line in the same style
(`<time> <level> <provider>[<event id>]: <message>`); the live view reads the
last 100 events and then polls every 2 seconds for newer record IDs.
`wevtutil epl` exports the `.evtx` file. The query values must be one of the
offered units or channels, priorities and ranges, so nothing else from the
request reaches the command line. The endpoints are `/system/logs/watch`,
`/system/logs/stream` and `/system/logs/download` (`?sel=&prio=&since=`,
`&format=native` for `.evtx`); the stream shares the limit of 16 open log
streams with the container logs.

### Events

`internal/events` runs `journalctl --priority=err
--output=short-iso-precise --all --follow --lines=all`, from `--since=<7 days
ago>` on the first start and from the journal time stored afterwards (in
UTC, to the microsecond), and restarts it with a growing delay if it ends.
Each line has the exact time, the host and the identifier with its PID. The events are stored in `events.dir` as JSON Lines, one file
per UTC day, and day files older than 7 days are deleted (at start and
hourly):

| File | Content |
|---|---|
| `events-YYYY-MM-DD.jsonl` | one event per line: `id`, `time`, `priority` (0–3), `priority_name`, `component`, `identifier`, `pid`, `host`, `message` |
| `reads-YYYY-MM-DD.jsonl` | `id`, `user`, `at` for each event of that day somebody read |
| `state.json` | the journal time to continue from |

`component` is the syslog identifier: the process name, `kernel`, or for a
container the tag of its journald log driver. The `id` is derived from the
host, identifier, PID, time and first line, so lines read again after a
restart are not stored twice. The files can be searched directly:

```sh
cd /var/lib/containerui/events
jq -c 'select(.component=="discovery")' events-*.jsonl
jq -r 'select(.priority<=2) | "\(.time) \(.component): \(.message)"' events-*.jsonl
grep -h '"component":"kernel"' events-*.jsonl
```

The page is `/system/logs` (`?component=&q=&unread=1`; the old `/events`
redirects there); opening an event posts to
`/events/<id>/open`, *Mark all shown as read* to `/events/read`. The newest
100,000 events are held in memory for the page.

Containers (Docker's journald log driver) and services writing to stdout or
stderr log one journal entry per line, so a stack trace arrives as many
entries. ContainerUI merges them as it collects them, taking the lines of
one host, identifier and PID as one stream: a line continues the
message before it from the same stream when it comes
within a second and is indented, a closing `}`, `]` or `)`, blank, a known
stack trace line (`Caused by`, `Traceback (most recent call last):`,
`Node.js v…`), text after a blank line, or the exception line ending a Python
traceback. A line that starts like a log record (`[`, `{`, a date, or a level
such as `ERROR`) always starts a new event, so separate messages logged at the
same moment stay apart. The further lines of an entry with newlines, which
journalctl prints indented below it, always belong to its message.

The journal has everything a container writes to stderr at err, also its
warnings and log lines, so the level a message names decides: when its
first line names a level below error in a leading `[…]` group (`[warn ]`,
`[log   ]`, `[info]`), as an upper case word at its start (`INFO:root`,
`WARN`) or in a field (`level=info`, `"level":"debug"`), the message is
dropped with all its lines. A level of crit or worse (`FATAL`, `[critical]`)
sets the event's priority; a message naming no level is kept as err.

The page shows the first non-blank line of each event and the number of
further lines, and the whole message when opened. When the merge rules change,
the next start imports the last 7 days from the journal again; read marks are
kept for the events whose id stays the same.

`cmd/eventparse` (not packaged) reads journalctl output from stdin and
prints the events ContainerUI would store, parsed and merged the same way:

```sh
journalctl --priority=err --output=short-iso-precise --since=-1h | eventparse [-text]
```

### Adding a driver

Implement `runtime.Runtime` in a new package under `internal/runtime/`,
register it in `init()` with `runtime.Register("name", factory)`, and import
it in `cmd/containerui/main.go`. Report unsupported features through
`Capabilities()` so the UI hides them.

Another docker-compatible CLI only needs a new `Flavor` in
`internal/runtime/cli/flavor.go` (binary, version command, error
classification, volume drivers) and an entry in `Flavors`.

## Security notes

- Passwords are stored as bcrypt hashes. Unknown users still go through a
  bcrypt compare, so usernames can't be probed by timing. Repeated failed
  logins per client IP and username are locked out with exponential backoff.
- Optional or required two-factor sign-in (TOTP). Until the code is
  entered there is no session, only a pending sign-in limited to `/login`
  that lasts 5 minutes and ends after 5 wrong codes. Code failures are also
  throttled per client IP and account. A code works only once, and recovery
  codes are stored as SHA-256 hashes.
- Sessions are server-side; the cookie is `HttpOnly`, `SameSite=Strict`, and
  `Secure` when TLS is on.
- Every state-changing request needs a per-session CSRF token and must come
  from the same origin.
- A strict Content-Security-Policy is set; all assets, including htmx 2.0.4
  xterm.js and Ace, are embedded in the binary. The terminal page and the
  volume file editor alone also allow inline *styles*
  (`style-src 'unsafe-inline'`), which xterm.js and Ace need for their
  renderers; scripts stay restricted to `'self'`. Volume files are sent to
  the browser as `application/octet-stream` with `nosniff` and a `sandbox`
  policy, so a file is never shown as a page of ContainerUI.
- The terminal WebSocket requires a signed-in session, the session's CSRF
  token and a same-origin `Origin` header. The server repeats the shell check
  itself; nothing the browser sends selects the command that runs. Open
  terminals close when the session ends (checked every 30 s; typing in a
  terminal counts as activity, an idle one does not keep the session alive).
  Terminal open/close is logged with user and container, never the content.
- The log endpoints are read-only GETs behind the sign-in. A live log stream
  closes when the session ends (checked every 15 s; watching does not keep
  the session alive), at most 16 streams can be open at once, and the page
  inserts log output as text, never as HTML. Downloads and watch open/close
  are logged with user and container.
- On Linux, passwords are checked by PAM and access additionally requires
  permission on the runtime's socket, so only people who could use docker /
  podman directly can use the UI.
- All user input is validated before it reaches the CLI and is passed as
  separate arguments (no shell), so values can't be read as flags.
- Network create, delete, prune, connect and disconnect are validated
  before they reach the CLI: names; subnets, gateways and IP ranges (which
  must lie inside the subnet); aliases; IPv4 addresses. Each operation is
  logged with the user.
- A compose file can do everything compose can, including bind-mounting any
  host path and `privileged: true`. Deploying one therefore needs the same
  trust as using the runtime directly. Every compose operation is logged
  with user and project. Project names are validated, so stored files
  cannot leave `compose_dir`.

## Development

```powershell
go test ./...                                              # unit + web tests
go test -tags integration ./internal/runtime/cli/...       # against real wslc (pulls alpine)
go test -tags integration ./internal/runtime/dockerapi/... # API vs. CLI on real docker/podman (reads only)
go run ./cmd/containerui -config config.yaml -driver fake -debug
```

## License

MIT, see [LICENSE](LICENSE). The open-source components ContainerUI contains
and their licenses are listed in [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md);
the packages install it beside the binary, and the System page links to it.
