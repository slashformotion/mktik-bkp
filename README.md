# mktik-bkp

`mktik-bkp` is a small one-shot Go utility that backs up MikroTik
RouterOS configurations over SSH and keeps a configurable number of
generations on disk. It is not a daemon — run it from a systemd timer
or any other scheduler.

Inspired by the MikroTik backup script in
[badele/nix-homelab](https://github.com/badele/nix-homelab/blob/main/modules/nixos/features/mikrotik/backup-script.nix)
by [badele](https://github.com/badele).

> [!CAUTION]
> This tool connects to your routers with credentials that can read the
> entire device configuration. Before pointing any third-party project
> at RouterOS, take the time to understand the device itself: what its
> users, groups and policies allow, which services are enabled, and
> what your firewall exposes. A backup user with broader permissions
> than it needs — or an administrator who can't explain what each
> policy in the user's group does — is the easiest way in for an
> attacker. If that paragraph just described you, read RouterOS's
> documentation on `/user` groups and policies first, and only then
> decide what this (or any other) tool is allowed to see. Mistakes here
> don't cost you a backup; they can cost you the router and the security of the data of all the users of the network.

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
mktik-bkp config-validate -c ...   # validate a config: no secrets read, no network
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

### Lock the backup user down on your mikrotik devices

> [!WARNING]
> WARNING: mikrotik devices are generaly considered secure ***IF CONFIGURED CORRECTLY AND KEPT UP TO DATE***. 
> YOU ARE RESPONSIBLE FOR THE SECURITY OF YOUR DEVICES. Mktik devices allow us to use them in the way we see fit, this also gives significant responsability to the admin of the routers/switches.

The backup user can read the full device configuration, which makes it
one of the most sensitive credentials in your network. Lock it down on
the router side, not just on the backup host:

1. **One group, two policies.** Create a dedicated group granting
   nothing but read access and SSH login — no `api`, `ftp`, `web`,
   `winbox`, `password`, `test`, `sniff`, `romon`, `rest-api`,
   `local`, `reboot` or `policy`:

   ```
   /user group add name=bkp-group policy=read,ssh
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

## systemd

`packaging/` contains an _example_ oneshot unit and a timer (I am not a systemd expert, use at your own risks). On NixOS, prefer the module above.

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

### Secrets from sops-nix / agenix under `DynamicUser`

With `DynamicUser=yes` the process runs as a transient UID, and secret
managers expose their files as `root:root 0400` — so
`permission denied` on `parsing known_hosts` (exit code 1) means the
service user cannot read the file, not that the tool misbehaved. Two
ways out:

- **`LoadCredential=`** (preferred): have PID1 (root) pass the secret
  to the unit, so no shared group is needed:

  ```nix
  systemd.services.mktik-bkp.serviceConfig.LoadCredential = [
    "known_hosts:/run/secrets/mikrotik/rb5001/known_hosts"
    "ssh_key:/run/secrets/mikrotik/rb5001/ssh_key"
  ];
  ```

  Then reference the credential path in the config:
  `known_hosts = "/run/credentials/mktik-bkp.service/known_hosts"` and
  likewise `ssh_key_file`.

- **Group + `SupplementaryGroups=`**: give the secret a group
  (`group = "mktik-bkp"; mode = "0440";` for sops-nix) and add
  `SupplementaryGroups = [ "mktik-bkp" ];` to the unit — the commented
  hint at the bottom of `packaging/mktik-bkp.service`.

Whatever you choose, fix **every** secret the config references:
`known_hosts` is checked first, but the SSH key fails the same way
right after.

## Development

```sh
make build
make test
make vet
```

### Nix friendly !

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

### NixOS module

The flake exposes `nixosModules.default`, which sets up the oneshot
service, the timer and the sandboxing for you. The configuration is a
typed option tree mirroring the tool's TOML schema — routers are keyed
by name, secrets are referenced by *source path* and wired through
systemd credentials:

```nix
{
  imports = [ mktik-bkp.nixosModules.default ];

  services.mktik-bkp = {
    enable = true;

    # systemd timer (OnCalendar syntax, see systemd.time(7)).
    schedule = "*-*-* 03:00:00";
    randomizedDelay = "10m";
    # false by default: catch up on backups missed while the machine
    # was off. Enable this on laptops and desktops.
    persistent = false;

    # extra CLI args, e.g. [ "-v" ] or [ "-n" ]
    extraArgs = [ ];

    # sops-nix/agenix-rendered known_hosts file, loaded as a systemd
    # credential (0400 root-owned files are fine). When unset, the
    # tool uses /etc/ssh/ssh_known_hosts.
    knownHostsFile = "/run/secrets/mikrotik/known_hosts";

    # Global [backup] section.
    backup = {
      keep = 10;
      timeout = "60s";
      showSensitive = true;
    };

    # Keyed by router name; the name becomes part of the backup
    # filenames. outputDir defaults to /var/lib/mktik-bkp/<name>.
    routers = {
      home-rbx = {
        host = "192.168.88.1";
        user = "backup";
        keySource = "/run/secrets/mktik-bkp/home-rbx";
      };
      cabin-hex = {
        host = "10.10.0.2:22";
        user = "backup";
        outputDir = "/mnt/nas/backups/cabin-hex";
        keySource = "/run/secrets/mktik-bkp/cabin-hex";
        showSensitive = false;  # per-router override of backup.showSensitive
        # keep = 5;             # per-router override of backup.keep
        # passphraseSource = "/run/secrets/mktik-bkp/cabin-hex.pass";
      };
    };
  };
}
```

The module:

- renders the TOML with `pkgs.formats.toml` from the typed options and
  runs `mktik-bkp -c <rendered>`, or your own file via
  `services.mktik-bkp.configFile`;
- passes each router's `keySource` and `passphraseSource` to the unit
  with systemd's `LoadCredential`, and renders the config to point at
  `/run/credentials/mktik-bkp.service/` — so the secret files may be
  `0400` and owned by `root`, exactly how sops-nix and agenix render
  them by default. Never pass secret paths through the config itself:
  the credential options are the only way a `DynamicUser` service can
  read them;
- loads `services.mktik-bkp.knownHostsFile` as the `known-hosts`
  credential the same way;
- runs the service as a `DynamicUser` with `StateDirectory = mktik-bkp`
  and the same hardening block as `packaging/mktik-bkp.service`;
- derives `ReadWritePaths` from the routers' `outputDir`s — output
  directories outside `/var/lib/mktik-bkp` must have their parent
  directories pre-created with suitable permissions, since the
  sandboxed service cannot create them;
- validates the configuration at every rebuild: schema violations
  (bad router names, duplicate output dirs, empty router list) fail at
  evaluation time, and `system.checks` runs
  `mktik-bkp config-validate` — a side-effect-free pass that touches
  no secret file and no network — so even a bad `timeout` or
  `keep` fails the rebuild with the tool's own error message.

### Releases

Push a tag to publish a release:

```sh
git tag v0.2.0 && git push origin v0.2.0   # or: jj tag set v0.2.0
```

The release workflow (`.github/workflows/release.yml`) will run.
