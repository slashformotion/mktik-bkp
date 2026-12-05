# mktik-bkp

`mktik-bkp` is a small one-shot Go utility that backs up MikroTik
RouterOS configurations over SSH and keeps a configurable number of
generations on disk. It is not a daemon — run it from a systemd timer
or any other scheduler.

## How it works

1. Read a TOML configuration file containing no secret values — only
   paths to files that contain them (nix-sops friendly).
2. For each router, connect over SSH with public key auth, run
   `export` (or `export show-sensitive`), and save the result to
   `<output_dir>/<router_name>_<timestamp>.rsc`.
3. Prune old backups, keeping the newest `keep` files per router
   directory.
4. Exit codes: `0` on success, `1` on configuration error, `2` if any
   router failed. Routers are independent: one failure never stops the
   others.

## Usage

```
mktik-bkp -c /etc/mktik-bkp/mktik-bkp.toml
mktik-bkp -c ... -n   # dry run: connect and export, but write nothing
mktik-bkp -c ... -v   # debug logging
```

## Documentation

Both the Nix package and `make install` ship man pages:

- `man mktik-bkp` — the CLI: options, exit status, examples.
- `man mktik-bkp.toml` — the configuration file format.

## Configuration

Default path: `/etc/mktik-bkp/mktik-bkp.toml`.

```toml
[[routers]]
name = "home-rbx"
host = "192.168.88.1"                # host, or host:port
user = "backup"                      # SSH user on the router
output_dir = "/var/lib/mktik-bkp/home-rbx"
ssh_key_file = "/etc/mktik-bkp/keys/home-rbx"
# passphrase_file = "/etc/mktik-bkp/keys/home-rbx.pass"
# keep = 5                           # per-router override

[[routers]]
name = "cabin-hex"
host = "somewhere-over-internet.com:22222"
user = "backup"
output_dir = "/mnt/nas/backups/cabin-hex"
ssh_key_file = "/etc/mktik-bkp/keys/cabin-hex"

[backup]
keep = 10                            # generations to keep (default 10)
timeout = "60s"                      # per-router SSH timeout (default 60s)
show_sensitive = true                # run "export show-sensitive"
                                     # default: false; overridable per router
# known_hosts = "/etc/mktik-bkp/known_hosts"  # default: /etc/ssh/ssh_known_hosts
```

A few things worth knowing:

- `keep` (number) and `show_sensitive` (bool) can be overridden per
  router; unset values fall back to the `[backup]` global.
- Every router needs `ssh_key_file`; authentication is public key
  only. `passphrase_file` is optional.
- Secret files have their trailing newlines trimmed; every other byte
  is used verbatim.
- Host keys are verified strictly against the `known_hosts` file — a
  router whose key is unknown fails rather than being trusted blindly.
  Add keys with:

  ```
  ssh-keyscan -H 192.168.88.1 >> /etc/ssh/ssh_known_hosts
  ```

- `.rsc` exports only restore on devices running the same or a
  compatible RouterOS version. With `show_sensitive = true` they
  contain passwords, so keep `output_dir` private — the tool creates
  directories with mode 0700 and files with mode 0600.

### Lock the backup user down — hard

The backup user can read the full device configuration, which makes it
one of the most sensitive credentials in your network. Lock it down on
the router side, not just on the backup host:

1. **One group, two policies.** Create a dedicated group granting
   nothing but read access and SSH login — no `api`, `ftp`, `web`,
   `winbox`, `password`, `test`, `sniff`, `romon`, `rest-api`,
   `local`, `reboot` or `policy`:

   ```
   /user group add name=bkp-group policies=read,ssh
   /user add name=bkp group=bkp-group
   ```

   The policy list is exact, not additive — and don't reuse the
   built-in `read` group, which enables many more policies.

2. **Key-only login for that user.** Add the backup host's public key
   to the user (WinBox: System → Users, or `/user ssh-keys import
   user=bkp public-key-file=...`), and don't let the account fall back
   to a password: set a long random one and never use it. For extra
   defense in depth, restrict SSH login for other users via `/ip ssh`.

3. **Know the `show_sensitive` trade-off.** RouterOS only reveals
   secrets to users with the `sensitive` policy. With the minimal
   group above, even `show_sensitive = true` yields no passwords —
   depending on the RouterOS version, secrets are either redacted or
   the export is refused outright (the tool's sanity check then fails
   loudly rather than saving an empty config). If your backups must
   include credentials:

   ```
   /user group set bkp-group policies=read,ssh,sensitive
   ```

   From that point the account can read every secret on the device,
   which is exactly why the output directory stays private (0700/0600)
   and why the hardened systemd unit (`DynamicUser`,
   `ProtectSystem=strict`) matters.

4. **Rotate and monitor.** Regenerate the key periodically and watch
   `/log` on the device: logins from the backup account should only
   ever match the timer schedule.

## systemd

`packaging/` contains a oneshot unit and a timer:

```sh
sudo make install
sudo cp packaging/mktik-bkp.service packaging/mktik-bkp.timer \
  /etc/systemd/system/
# edit /etc/mktik-bkp/mktik-bkp.toml, then:
sudo systemctl daemon-reload
sudo systemctl enable --now mktik-bkp.timer
```

Note that `ReadWritePaths=` in `mktik-bkp.service` must cover every
`output_dir` from the config (the example ships with the parent
`/var/lib/mktik-bkp`).

## Development

The repository uses [Jujutsu](https://jj-vcs.github.io/jj/) (`jj`),
colocated with git — a plain `git clone` works too.

```sh
make build
make test
make vet
```

### Nix

The repository is a flake:

```sh
nix develop              # dev shell: go, gopls, gofumpt, delve, gotestsum,
                         # openssh, gnumake, nixfmt
nix build                # binary lands in ./result/bin/mktik-bkp
nix run . -- -c /etc/mktik-bkp/mktik-bkp.toml
nix profile install .    # or install into your profile
nix fmt                  # format the nix files
```

`package.nix` is a plain nixpkgs `buildGoModule` derivation, so the
package also builds on NixOS, home-manager or any other flake
consumer:

```nix
environment.systemPackages = [ mktik-bkp.packages.${pkgs.system}.default ];
```

### Releases

Push a tag to publish a release:

```sh
git tag v0.2.0 && git push origin v0.2.0   # or: jj tag set v0.2.0
```

The release workflow (`.github/workflows/release.yml`) then builds
linux/amd64 and linux/arm64 binaries with the tag as the version,
bundles each with the README, man pages and systemd units into a
`.tar.gz`, publishes a GitHub release with auto-generated notes, and
attaches a `sha256sums.txt`.

### Layout

- `cmd/mktik-bkp` — entry point: flags, wiring, logging.
- `internal/config` — TOML loading, validation, secret-file reading.
- `internal/sshclient` — SSH connection, host key verification, export.
- `internal/backup` — atomic write, rotation.
- `packaging` — systemd units and an example config.
- `docs` — man pages: `mktik-bkp(1)`, `mktik-bkp.toml(5)`.
- `package.nix`, `flake.nix` — Nix package and dev shell.
- `.github/workflows/ci.yml` — format check, vet, `-race` tests, builds,
  Nix build and `nix flake check`.
- `.github/workflows/release.yml` — releases on `v*` tags: binaries,
  checksums, GitHub release.

The SSH tests run against an in-process Go SSH server
(`internal/sshclient/integration_test.go`), so no router and no network
access are needed in CI: the mock answers exec requests with a fake
export, and tests cover the happy path, host key verification failures
and client key rejection.

## Inspiration

This project is inspired by the MikroTik backup script in
[badele/nix-homelab](https://github.com/badele/nix-homelab/blob/main/modules/nixos/features/mikrotik/backup-script.nix)
by [badele](https://github.com/badele).
