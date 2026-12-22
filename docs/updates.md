# 11Deploy releases and recovery

The 11SYS installer and release host must be commissioned together. The
configured HTTPS base is `https://11sys.co/11deploy/releases`. A checkout
alone does not publish that URL or enable an offer.

## Build and stage

Keep the Ed25519 signing key on the signing machine, outside this repository
and the publishing directory. Set `ELEVEN_SIGN_KEY` to its absolute path.
Use OpenSSL 3 or newer. Only for a **new** signing identity, generate it with
`./scripts/release.sh keygen` and protect a separate backup. Losing or
changing it requires an independent trusted migration on installed hosts.

Build an approved, previously unused numeric version from a clean checkout.
For example, with VERSION set to the approved major.minor.patch value and
STAGING set to a fresh absolute staging directory, run

```sh
./scripts/site.sh "$STAGING"
./scripts/release.sh stable "$VERSION" "$STAGING/releases"
```

The first command assembles a standalone website, setup guide and API reference.
It excludes the management UI and state. The second produces a verification
key, signed per-architecture manifests and Linux amd64/arm64 archives.
Use a separate staging directory for beta. Neither command uploads anything.
The 11SYS storefront has its own pages under `/11deploy`. Stage only the
`releases` subdirectory there when commissioning that origin.

Compare the SHA-256 fingerprint of release.pub with the 11SYS installer pin
over a trusted channel. Keep all previous immutable archives and other
channels when merging the new files into the origin. Install only the public
files with read permissions for the static server. Prefer an atomic directory
switch. Otherwise upload archives before manifest/signature pairs. Serve
manifests and signatures without caching or redirects. Mismatched pairs
fail closed. Check both architectures before enabling 11SYS provisioning.
The origin must be reachable before the first VPS can bootstrap.

Manifests expire after 90 days. Monitor expiry and refresh the signatures
before the deadline using the original archive digests, or publish a newer
approved version. Never rebuild or replace a published version in place.

## VPS operation

11SYS first boot installs a pinned public verification key in
`/etc/11deploy/release.pub` and the HTTPS base URL in `/etc/11deploy/origin`.
Keep the directory root-only. Optional file `channel` contains stable
(default) or beta. Switching channels never downgrades. Local dev builds
cannot self-update. A manual install needs an independently verified key,
versioned release and origin before installation for timer activation.

Check the installation as root.

```sh
11deploy version
11deploy update --check
systemctl is-active 11deploy.service 11deploy-update.timer
systemctl list-timers 11deploy-update.timer
journalctl -u 11deploy-update.service -n 30
```

The persistent timer runs at 04:15 with up to 30 minutes of random delay
in host time. The paired panel's **Docs** page toggles the
`/etc/11deploy/paused` marker. Scheduled starts skip paused hosts. Manual
`11deploy update` remains available. The updater verifies the signed channel,
platform, version, expiration and archive digest. It waits for the host lock,
backs up every site and atomically replaces the installed executable. Keep
space available for backups and copy them off the VPS. Only the binary,
embedded panel and guides change. Migrate service units, the gateway image,
Docker, OS and incompatible state formats separately.

The panel restarts and browser sessions must reconnect. The gateway and
applications keep running. The updater checks for the expected version
on the private health endpoint with readable state and a running gateway.
It tries to restore and restart the previous binary on failure.
A recorded activation attempt blocks automatic retries of that same archive.
Fix the cause before using `11deploy update --retry`. A newer package with
a different digest can proceed normally.

## Manual recovery

If the service remains unhealthy, inspect both unit logs. Pause scheduled
updates, wait for any active update to finish and check which version is
installed. An automatic restore consumes the previous hard link. If a known
good `/usr/local/bin/11deploy.previous` still exists, stop the panel, copy
it to a temporary executable in the same directory, rename it over
`/usr/local/bin/11deploy` and restart `11deploy.service`. Otherwise recover
the executable from a separately verified compatible archive. Check
`curl -fsS http://127.0.0.1:11911/healthz`, `11deploy list` and public
HTTPS responses before resuming. A panel rollback does not restore site
content, database state or uploaded files.
