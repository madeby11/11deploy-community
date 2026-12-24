# 11Deploy

[![MIT License](https://img.shields.io/badge/license-MIT-171d1c)](LICENSE)
[![Go](https://img.shields.io/badge/Go-1.26%2B-007d9c)](go.mod)
[![Linux](https://img.shields.io/badge/Linux-amd64%20%7C%20arm64-ffb4ae)](#install-on-linux)

[Install](#install-on-linux) · [Sign in](#choose-how-to-sign-in) · [Deploy from GitHub](#deploy-from-github) · [Server usage](#server-usage) · [API reference](https://11sys.co/11deploy/reference)

![11Deploy dashboard showing host resources, site health and GitHub auto deploy](docs/dashboard.webp)

*Community panel with illustrative sites and usage data.*


Deploy GitHub projects, static sites and trusted Docker images to a single Linux host. A Go
binary includes the CLI and the browser panel. Caddy handles routing and
automatic HTTPS in public mode. See [the architecture decision](docs/architecture.md).

This is a single-operator pilot. An approved session can run application images
and access their data. Only approve a browser that you control. Use a dedicated
host, current Docker Engine and a local Unix socket.

[Source on GitHub](https://github.com/madeby11/11deploy-community) · [OpenAPI 3.1](web/openapi.json) · [Scalar reference](https://11sys.co/11deploy/reference)

## 11SYS VPS setup

[11Deploy](https://11sys.co/11deploy) · [Setup guide](https://11sys.co/11deploy/docs) · [Panel API](https://11sys.co/11deploy/api)

The public API page is a reference. Management requests go to your panel
over HTTPS or an SSH tunnel. The public website has no access to your VPS.

The 11SYS one-click installer is gated until a fresh VPS has installed
the signed release from the public origin.
It installs the signed stable build, public site gateway
and scheduled backups and updates. The panel stays on loopback until you enable a dedicated HTTPS hostname.
Once connected, open **Docs** for the setup guide and update preference, or
**API** for the internal panel API. The guide also works before pairing.
See [updates and recovery](docs/updates.md) for installation and publishing details.

## Install on Linux

Requires systemd, Docker Engine, Bash and an x86-64 or ARM64 machine. Build the
two archives with Go 1.26 or newer using `./scripts/build.sh`. Extract the matching
archive into a new directory on the target machine. Run one of these commands
from that directory as root on a fresh installation.

```sh
# Local HTTP on 127.0.0.1:11880, no public listeners
./scripts/install-linux.sh

# Public HTTP and HTTPS on ports 80 and 443
./scripts/install-linux.sh --public
```

Choose the mode before initialization. Reinstall with the same mode. The
installer sets up the CLI, gateway, local panel service and a nightly backup
timer at 03:15 host time. It does not provision DNS, install Docker, configure
SSH, or open firewall ports. Public mode needs DNS pointing at the host and
inbound TCP 80 and 443. Verify the external HTTPS response separately.

## Choose how to sign in

### HTTPS with password or passkey

[Preview the sign-in screen](docs/signin.webp)

On a public installation, point a dedicated DNS name at the VPS. Use a fresh
hostname under your control that has never served an application. Replace
`operator` and `panel.example.com` and run once in a terminal on the VPS.

```sh
sudo 11deploy admin operator panel.example.com
```

Enter a unique 15–256 character password at the hidden prompt. Once Caddy
has obtained a certificate, open **https://panel.example.com** with your own
hostname. Sign in, open **Sites → Passkeys**, confirm your password and
choose **Add passkey**. The next sign-in can use either method. A passkey
requires browser support and device verification. **Remove all passkeys**
ends other HTTPS sessions. SSH approval remains available independently.

For recovery, `sudo 11deploy admin reset operator panel.example.com` replaces
the account, invalidates HTTPS sessions and clears passkeys. Run
`sudo 11deploy admin off` to return to SSH only. Retire the panel hostname
from DNS before reassigning it. Keep port 11911 private in both modes.

### Private SSH tunnel (default)

Use an SSH tunnel from your workstation. Replace HOST with your own SSH target.

```sh
ssh -N -L 11911:127.0.0.1:11911 HOST
```

Open **http://127.0.0.1:11911** in your browser. Run the approval command
shown there as the operator on the host, using sudo if needed. Approval requests
expire after three minutes. Sessions last eight hours or until sign-out or
service restart. For local mode
forward port 11880 as well to open sites from another computer.

## Server usage

**Sites → Server** refreshes every five seconds while visible. CPU needs two
samples. Memory uses Linux MemAvailable. Disk covers the filesystem holding
11Deploy state. Panel RSS counts this process alone. It excludes the gateway,
Docker, builds and app containers. Unavailable values appear as a dash.

For a repeatable comparison, use the same fresh Linux VM size, image, Docker
version and site for each deployment tool. Record whole-host memory before
installation, after five idle minutes and during the same build. Check disk
and CPU over the same interval. Compare multiple runs and record the tool
versions. [Published sizing guidance](https://11sys.co/11deploy#compare)
helps you pick a starting machine.

## Try it locally

```sh
go build -o 11deploy .
./11deploy init
./11deploy deploy examples/local.json
./11deploy serve
```

Open http://127.0.0.1:11911 and run `./11deploy approve CODE` in a second
terminal from the same directory, replacing CODE with the displayed code.
Visit http://localhost:11880 to check
the sample. Default state lives at /var/lib/11deploy on Linux and
~/11/local/11deploy/state on macOS. Set ELEVEN_HOME to an absolute private
directory for an independent installation. Set ELEVEN_PORT before local init
to select another unprivileged port. Use the same environment for all commands.

## Deploy from GitHub

1. Choose **GitHub** on an empty host or **New site → GitHub**.
2. Paste a trusted repository URL or `owner/repo`, or choose **Browse
   repositories** for a connected private repository. **Check access**
   verifies the repository and branch and shows the current commit before
   building. Review the suggested name and enter your hostname in public
   mode. Local mode suggests a `.localhost` address.
3. Optionally enable **Auto deploy**, then choose **Deploy site**. Use
   **Manage** for **Deploy latest commit**, **Edit settings**, backups and
   rollback. **Activity** shows the last 100 deployment, rollback and failed
   branch check events. Refresh the list to see background changes.

**Deployment settings** lets you select a branch, project folder, build
method, port and health check. By default 11Deploy resolves the default
branch on first import and checks the selected folder in this order.

| Detected file | Behavior |
| --- | --- |
| Dockerfile | Build with local Docker BuildKit. Set the HTTP port if the image does not expose exactly one TCP port. |
| package.json | Run `npm ci` and `npm run build` in Node 22 Alpine. Include package-lock.json. Serve the static output from `dist` or a chosen folder such as `build`. |
| index.html | Publish static web assets directly. Use a dedicated public directory. Hidden files, Markdown and LICENSE are omitted. Unexpected file types stop deployment. |

Use a Dockerfile for server-rendered apps, other runtimes or custom builds.
Builds have a 15-minute timeout. Archives are limited to 32 MiB compressed,
5000 entries, and 128 MiB extracted from the chosen folder. Symlinks are
rejected. Keep secrets outside the repository. Submodules and Git LFS
objects are not fetched separately.

### Automatic subdomains, runtime variables and logs

- Point a wildcard such as `*.apps.example.com` to the public host. Save
  `apps.example.com` under **Sites → Site domain**. New sites suggest a
  hostname from the site name. Change it before deploying if needed.
- For Dockerfile and image deployments, **Runtime variables** accepts
  `KEY=value` or `-KEY` per line. Unlisted keys are preserved. The panel
  shows names only. Release-specific files have mode 0600 and are stored
  unencrypted on the host. Rollback restores the previous environment.
  Keep a separate secure copy for disaster recovery. CLI env files remain
  host-managed. Values are never supplied as build arguments.
- Open **Live logs** on a site for recent application output or the last
  panel build. Each view is capped at 64 KiB. Build output is kept in
  memory for one deployment. For host-managed env files use Docker logs
  on the host. Treat all output as sensitive even with masking enabled.

### Connect a private repository

On the HTTPS panel, choose **GitHub → Create GitHub App** and confirm on
GitHub in the same tab. After returning, choose **Install app on GitHub**,
select repositories in your personal account and refresh the list. This
private app requests read access to contents and push events. Its private
key and webhook secret stay in the protected panel connection file.
Installation tokens renew automatically. Disconnecting removes local
access. Uninstall or delete the app separately on GitHub.

For a personal access token, including over the SSH tunnel:


1. Open **GitHub** in the navigation bar or choose **Connect GitHub** on
   the new site page. Sign in over HTTPS or pair through your SSH tunnel.
2. Follow the link to create a fine-grained personal access token. Select
   the repository owner, only the repositories you need and read-only
   **Contents** access. Paste it in the masked field and select **Connect
   GitHub**. Never include credentials in URLs or site settings.
3. Filter the loaded private repositories and choose **Select**. Use
   **Load more** to browse additional pages. 11Deploy checks the default
   branch. Choose a different branch or folder in **Deployment settings**.
   Review the summary and choose **Deploy site**.

One connection is shared across this host. A successful listing verifies
the credential. The branch check verifies access to the selected source.
The actual archive download and build happen at deployment. The lock icon
on a deployed site reflects visibility at the time of deployment.

11Deploy stores the panel connection in `github-panel.token` in its state
directory, unencrypted with mode 0600. The token is never returned to the
browser. **Disconnect GitHub** removes the panel credential. Existing sites
continue to run. Private deployments and updates need a valid connection.
Revoke the old token separately in GitHub when it is no longer needed.

Alternatively, provision a raw token in `github.token` inside the state
directory, mode 0600, owned by the operator. This file takes precedence.
While present, the panel cannot change or remove the connection. Remove
any previous panel connection before switching to host management.
Keep both files out of builds, application environments and source control.
Every signed-in operator can deploy from every repository the credential
can access.

Only connect trusted repositories and branches. Anyone who can push to a
watched branch can run build instructions on the host's Docker builder and
deploy code with access to that site's runtime credentials and storage.
Application resource limits do not apply to image builds.

### CLI example

This example publishes an existing static folder from a GitHub repository.

```json
{
  "name": "studio",
  "domain": "studio.localhost",
  "github": {
    "repo": "owner/project",
    "branch": "main",
    "directory": "public",
    "build": "static",
    "auto": true
  }
}
```

Use exactly one of `github`, `static` or `image`. Omit `build` to detect it.
The other build values are `dockerfile` and `npm`. Use `github.output` for an
npm output folder. The app's `port` and `health` remain top-level fields.

### Automatic updates and failure handling

With **Auto deploy** on, the running panel service checks the selected
branch every five minutes over outbound HTTPS. Signed GitHub App pushes to
`/hooks/github` on the HTTPS panel also trigger a branch check. Polling
works without inbound webhooks or an open browser. A busy host can defer an update to the next check.
The service pins the repository ID, branch and build method, then downloads
the archive by exact commit. Several pushes between checks yield one
deployment of the latest head. GitHub access failures are retried. A bad
source, failed build or failed candidate health check blocks that revision
until a new commit or a manual retry. Check **Activity** for the failure.

The old container stays available during startup. After routing changes,
11Deploy checks the candidate once per second for three rounds for static
files or ten for images. A failed check switches traffic back. Local mode
also probes the gateway. Public DNS and TLS need separate verification.
This short check does not monitor later outages. A manual rollback pauses
auto deploy. Restoring a backup creates a standalone snapshot without a
GitHub connection. Nightly backups wait for active operations to finish.

## Upload or use a Docker image

Choose **Upload** or **Docker** in the new site form. Upload a single HTML file, a ZIP with
index.html at the root (32 MiB upload, 128 MiB unpacked), or specify a trusted
Docker image and its internal HTTP port. Local mode accepts localhost,
*.localhost and *.test names. The latter may require a hosts file entry.
Use **Manage** to deploy a new release, back up, or roll back.

For CLI deployment use `11deploy deploy site.json`. A static directory is
relative to the site file. Publish a dedicated output folder. Hidden paths
are skipped and links are rejected. Never point it at a source tree.

For persistent data or PostgreSQL, create the site from the CLI. Example
configuration for an application that listens on all interfaces on port 8080:

```json
{
  "name": "catalog",
  "domain": "catalog.localhost",
  "image": "registry.example.org/catalog:v1",
  "port": 8080,
  "health": "/health",
  "envFile": "/etc/11deploy/catalog.env",
  "data": true,
  "postgres": true
}
```

Use a private absolute envFile (mode 0600) with one KEY=value per line and
no shell expansion. For managed PostgreSQL 17, include POSTGRES_PASSWORD,
using a single non-empty value without surrounding whitespace. The application
receives this variable and PGHOST=db, PGUSER=postgres, PGDATABASE=postgres.
Use the password explicitly in your app. Changing the file does not rotate an
existing database password. Keep an independent protected copy. The data
volume mounts at /data. Domain, host-managed envFile path and persistence choices stay fixed
across releases. Use immutable image tags or digests. Docker reuses cached tags.
App limits are one CPU, 512 MiB RAM and 256 processes.

The candidate must return HTTP 2xx without redirection. The local gateway is
also tested after the switch. Rollback restores the previous container with
its original environment. It does not revert uploads or database writes.
Sites must tolerate concurrent startup and backward-compatible migrations.

## Operations and recovery

```sh
11deploy list
11deploy backup catalog
11deploy backup-all
11deploy rollback catalog
11deploy restore BACKUP_DIR recovered recovered.localhost /etc/11deploy/catalog.env
systemctl status 11deploy 11deploy-backup.timer
journalctl -u 11deploy-backup.service
```

Before each update or rollback, a backup must succeed. Each backup under
the state directory's backups/SITE folder includes release metadata, static
files or a saved image, and any managed PostgreSQL dump and /data archive.
The environment file and Caddy certificates are separate. Restore only
trusted backups. Use a **new name and domain** and empty volumes, then verify
the result. For static sites omit the final environment path. Use the same
CPU architecture when restoring Docker images. Failed restores can leave
volumes behind. Inspect them before retrying with a fresh name.

Backups are local, unencrypted and retained until manually removed. Monitor
disk usage from backups, built images and build cache and copy snapshots to protected off-host storage. Database dumps
and live file copies are separate operations. Pause writes for a coordinated
snapshot. No automated remote disaster recovery is included.

Re-run init in the original mode to reload the persisted routes. Do not
edit the generated Caddyfile. If an interrupted rollout leaves extra running
containers, check which release is active before removing anything.

## Checks

```sh
go test -race ./...
go vet ./...
shellcheck scripts/*.sh
node --check web/app.js
./scripts/smoke.sh
ELEVEN_TEST_DOCKER=1 go test -count=1 -run TestDockerGitHub -timeout 6m
```

The smoke test needs local Docker and port 11889. It creates a disposable
installation, checks a failed rollout and rollback, restores static files,
a PostgreSQL record and an uploaded file, then removes its own test resources.

The additional GitHub test uses port 11891, fixture GitHub responses and real
Docker builds on a disposable local Docker host. It checks branch updates,
rollback, port detection, a post-switch failure and an npm build. Docker
images and build cache can remain after the test.

## License

The 11Deploy code and documentation are available under the [MIT License](LICENSE).
