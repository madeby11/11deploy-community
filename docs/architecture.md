# Decision 001 · A single host per installation

Accepted for the first pilot, 2026-12-21.

One trusted operator runs a Go CLI on a Docker host. The same binary
serves an embedded web panel on loopback. A terminal approval grants one
browser session access to the same operations as the CLI. The proxy needs
no Docker socket. No central database or cluster is required.

## Panel access

The default loopback listener requires terminal pairing. A public installation
can optionally add a dedicated Caddy hostname. Its HTTPS requests reach a
private Unix socket with an exact Host and Origin check. The local health
check and pairing endpoint stay on loopback. An interactive CLI prompt creates
one administrator. A random salt and Argon2id digest (32 MiB, two passes,
one lane) and WebAuthn credentials live in an owner-only file outside site
backups. The browser stores an eight-hour bearer ID in session storage.
Password checks allow six failed attempts per minute per panel. Discoverable
passkeys require user verification and a one-use two-minute challenge.
Resetting the account rotates the ID and invalidates its sessions and keys.

## Boundaries

- One Caddy gateway owns HTTP and HTTPS and persists its certificate data.
  Local mode only publishes HTTP on loopback. Public mode is explicit.
- Every site gets a bridge network. Only the gateway joins multiple site
  networks. Apps and databases publish no host ports. A static directory
  is copied into a fresh container. Dynamic sites supply a prebuilt image or a trusted GitHub project.
- Sites belong to one trusted operator. Docker networks are not a tenant
  security boundary. Keep untrusted workloads and sensitive customer data
  on separate hosts. Do not use a remote Docker context.
- A managed PostgreSQL instance and an optional named uploads volume live
  across releases. Credentials are supplied by file outside the repository.
  The operator must trust the app image with its environment and data.
- Host operations take a file lock. Start a candidate, probe it from the
  gateway, then switch routes with a graceful Caddy reload. The gateway
  configuration and release metadata are one atomically replaced file.
  Retain the preceding container for rollback. Recover after an interrupted
  operation by reconciling the gateway with the file on disk.
- Rollback switches code only. Candidates can write shared data before the
  switch. Use backward-compatible migrations and avoid concurrent workers
  during rollout. Backups provide a separate recovery path.

## Why this scope

A small CLI gives the pilot one deploy path for both static and dynamic
sites. Compose remains useful for building app images. We do not accept
arbitrary Compose files as deployment inputs because they can change host
ports, volumes and privileges. A cluster would add scheduling and certificate
coordination to a single-machine workload.

## GitHub sources and automatic rollouts

The panel service polls opted-in sites. It resolves each branch outside
the host lock, rechecks the release and opt-in under the lock, then uses
the existing deployment path. The numeric repository ID, commit SHA and
build settings travel with the release. Failed revisions are recorded on
the site. A separate bounded activity file is informational. It never
controls deployment. Read-only status uses an atomic snapshot so a build
does not block the dashboard.

An authenticated browser can supply a fine-grained token through a bounded JSON
request. The panel verifies private repository listing before atomically
saving the credential outside the gateway and release state. Disconnect
checks a separate, random connection version under the host lock. A stale
confirmation cannot remove a newer connection. Operator-managed token
files take precedence and cannot be modified by the panel. The browser
receives repository metadata and a connection version, never a saved token.

GitHub downloads use the host credential only at api.github.com. The
archive redirect is restricted to codeload.github.com. Source files are
extracted into a temporary build context, separate from operator files.
A Dockerfile or npm build is trusted code. Review branch permissions
before enabling automatic updates. A rollback always disables the watcher
on the restored release.

## Follow-up

Test two real domains only after a separate go-ahead. Before customer use,
verify encrypted off-host backups and full disaster recovery, resource sizing,
monitoring and isolation. The 11SYS Marketplace installer fetches a signed
stable release on first boot. Commission the [release origin](updates.md)
and test a new VM before enabling the catalogue entry.

## Console design

The panel uses local fonts and embedded assets. The community build ships its own SVG artwork. The browser UI needs no separate JavaScript build.
