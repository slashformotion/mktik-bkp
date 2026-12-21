{
  lib,
  pkgs,
  config,
  ...
}:

let
  cfg = config.services.mktik-bkp;

  format = pkgs.formats.toml { };

  unitName = "mktik-bkp";
  credentialDir = "/run/credentials/${unitName}.service";

  # The rendered TOML refers to secrets only through the credential
  # directory; the real (possibly 0400 root-owned) paths live in the
  # unit's LoadCredential below and are read by PID 1.
  credentialPath = name: "${credentialDir}/${name}";

  # One "name:file" LoadCredential entry per secret.
  loadCredentials =
    lib.concatLists (
      lib.mapAttrsToList (
        name: r:
        [ "${name}.ssh-key:${r.keySource}" ]
        ++ lib.optionals (r.passphraseSource != null) [
          "${name}.passphrase:${r.passphraseSource}"
        ]
      ) cfg.routers
    )
    ++ lib.optionals (cfg.knownHostsFile != null) [
      "known-hosts:${cfg.knownHostsFile}"
    ];

  # The typed option tree, rendered into the tool's TOML schema.
  # Optional router fields (keep, showSensitive, passphraseSource) are
  # omitted when null, so the tool applies its global defaults.
  renderedSettings = {
    backup = {
      keep = cfg.backup.keep;
      timeout = cfg.backup.timeout;
      show_sensitive = cfg.backup.showSensitive;
    }
    // lib.optionalAttrs (cfg.knownHostsFile != null) {
      known_hosts = credentialPath "known-hosts";
    };
    routers = lib.mapAttrsToList (
      name: r:
      {
        inherit name;
        inherit (r) host user;
        output_dir = r.outputDir;
        ssh_key_file = credentialPath "${name}.ssh-key";
      }
      // lib.optionalAttrs (r.passphraseSource != null) {
        passphrase_file = credentialPath "${name}.passphrase";
      }
      // lib.optionalAttrs (r.keep != null) {
        keep = r.keep;
      }
      // lib.optionalAttrs (r.showSensitive != null) {
        show_sensitive = r.showSensitive;
      }
    ) cfg.routers;
  };

  configFile =
    if cfg.configFile != null then
      cfg.configFile
    else
      format.generate "mktik-bkp.toml" renderedSettings;

  outputDirs = lib.mapAttrsToList (_name: r: r.outputDir) cfg.routers;

  # Router names become part of backup filenames and credential names,
  # mirroring the tool's own name validation.
  saneName = name: lib.strings.match "[A-Za-z0-9._-]+" name != null;

  assertions = [
    {
      assertion = cfg.configFile != null || cfg.routers != { };
      message = "services.mktik-bkp: no routers defined: add at least one entry to services.mktik-bkp.routers, or set configFile to use your own configuration file.";
    }
    {
      assertion = lib.all saneName (lib.attrNames cfg.routers);
      message = "services.mktik-bkp: router names must only contain letters, digits, '.', '_' and '-': they become part of the backup filenames.";
    }
    {
      assertion = lib.length (lib.unique outputDirs) == lib.length outputDirs;
      message = "services.mktik-bkp: duplicate outputDir: each router needs its own directory, or rotation would prune across routers.";
    }
  ];
in
{
  options.services.mktik-bkp = {
    enable = lib.mkEnableOption "mktik-bkp, the MikroTik RouterOS configuration backup";

    package = lib.mkOption {
      type = lib.types.package;
      default = pkgs.callPackage ../package.nix { };
      defaultText = lib.literalExpression "pkgs.callPackage ../package.nix { }";
      description = "The mktik-bkp package to run.";
    };

    schedule = lib.mkOption {
      type = lib.types.str;
      default = "daily";
      description = ''
        `OnCalendar` specification of the systemd timer, see
        {manpage}`systemd.time(7)`.
      '';
    };

    randomizedDelay = lib.mkOption {
      type = lib.types.str;
      default = "0";
      example = "10m";
      description = "Delay the timer invocation by a random amount of time to spread the load (`RandomizedDelaySec`).";
    };

    persistent = lib.mkOption {
      type = lib.types.bool;
      default = false;
      description = ''
        Whether the timer catches up on a backup missed while the
        machine was off (`Persistent` of the systemd timer). Enable
        this on machines that are not permanently on.
      '';
    };

    extraArgs = lib.mkOption {
      type = lib.types.listOf lib.types.str;
      default = [ ];
      example = [ "-v" ];
      description = ''
        Extra command line arguments passed to mktik-bkp, e.g. `-n` for
        a dry run or `-v` for debug logging.
      '';
    };

    configFile = lib.mkOption {
      type = lib.types.nullOr lib.types.path;
      default = null;
      description = ''
        Use this configuration file instead of rendering one from the
        typed options. The file must exist at runtime; only its path is
        managed by the module. The `system.check` validation, the
        derived `ReadWritePaths` and the `LoadCredential` wiring are
        skipped when a custom file is used.
      '';
    };

    knownHostsFile = lib.mkOption {
      type = lib.types.nullOr lib.types.str;
      default = null;
      example = "/run/secrets/mikrotik/known_hosts";
      description = ''
        Path to a known_hosts file used to verify the routers' host
        keys. The file is loaded as a systemd credential and exposed
        read-only to the service at
        `/run/credentials/mktik-bkp.service/known-hosts`, so it may be
        root-owned 0400 (as rendered by sops-nix or agenix) even though
        the service runs as a `DynamicUser`. When unset, the tool uses
        the system default `/etc/ssh/ssh_known_hosts`.
      '';
    };

    backup = {
      keep = lib.mkOption {
        type = lib.types.ints.positive;
        default = 10;
        description = "Number of backup generations to keep per router.";
      };

      timeout = lib.mkOption {
        type = lib.types.str;
        default = "60s";
        example = "90s";
        description = "Per-router SSH timeout, parsable by Go's time.ParseDuration.";
      };

      showSensitive = lib.mkOption {
        type = lib.types.bool;
        default = false;
        description = ''
          Run `export show-sensitive` instead of plain `export`, so the
          backups contain passwords. The backup user on the router then
          needs the `sensitive` policy.
        '';
      };
    };

    routers = lib.mkOption {
      description = ''
        The routers to back up, keyed by router name. The name becomes
        part of the backup filename and of the systemd credential names.
      '';
      type = lib.types.attrsOf (
        lib.types.submodule (
          { name, ... }: {
            options = {
              host = lib.mkOption {
                type = lib.types.str;
                example = "192.168.88.1";
                description = "Address to connect to, with or without `:port`.";
              };

              user = lib.mkOption {
                type = lib.types.str;
                example = "backup";
                description = "SSH user on the router.";
              };

              outputDir = lib.mkOption {
                type = lib.types.str;
                default = "/var/lib/mktik-bkp/${name}";
                defaultText = lib.literalExpression "/var/lib/mktik-bkp/<name>";
                description = ''
                  Directory where this router's backups are written.
                  Directories under `/var/lib/mktik-bkp` are created and
                  writable automatically (`StateDirectory`); anything
                  else (e.g. a NAS mount) must exist already and be
                  writable by the sandboxed service.
                '';
              };

              keySource = lib.mkOption {
                type = lib.types.path;
                example = "/run/secrets/mikrotik/rb5001/ssh_key";
                description = ''
                  Path to the router's private SSH key. The file is
                  loaded as a systemd credential (so it may be 0400
                  root-owned) and the rendered config points at the
                  credential path.
                '';
              };

              passphraseSource = lib.mkOption {
                type = lib.types.nullOr lib.types.path;
                default = null;
                example = "/run/secrets/mikrotik/rb5001/passphrase";
                description = ''
                  Path to a file holding the private key's passphrase,
                  loaded as a systemd credential like
                  {option}`keySource`.
                '';
              };

              keep = lib.mkOption {
                type = lib.types.nullOr lib.types.ints.positive;
                default = null;
                description = ''
                  Override {option}`backup.keep` for this router.
                '';
              };

              showSensitive = lib.mkOption {
                type = lib.types.nullOr lib.types.bool;
                default = null;
                description = ''
                  Override {option}`backup.showSensitive` for this
                  router.
                '';
              };
            };
          }
        )
      );
      default = { };
    };
  };

  config = lib.mkIf cfg.enable {
    inherit assertions;

    systemd.services.mktik-bkp = {
      description = "MikroTik configuration backup (mktik-bkp)";
      wants = [ "network-online.target" ];
      after = [ "network-online.target" ];

      serviceConfig = {
        Type = "oneshot";
        ExecStart = lib.escapeShellArgs (
          [
            "${lib.getExe cfg.package}"
          ]
          ++ cfg.extraArgs
          ++ [
            "-c"
            configFile
          ]
        );

        # Hardening. ReadWritePaths covers every router's outputDir
        # (the `-` prefix tolerates not-yet-existing directories); the
        # tool creates the directories themselves with mode 0700.
        DynamicUser = true;
        StateDirectory = "mktik-bkp";
        ReadWritePaths = map (d: "-${d}") outputDirs;

        # Secret files are opened by PID 1 (root) and exposed read-only
        # at /run/credentials/mktik-bkp.service/, where the rendered
        # config points. This way the key files may be 0400 root-owned
        # (as sops-nix and agenix render them) even though the service
        # runs as a DynamicUser.
        LoadCredential = loadCredentials;

        NoNewPrivileges = true;
        ProtectSystem = "strict";
        ProtectHome = true;
        PrivateTmp = true;
        PrivateDevices = true;
        RestrictAddressFamilies = [
          "AF_INET"
          "AF_INET6"
          "AF_UNIX"
        ];
        RestrictNamespaces = true;
        LockPersonality = true;
        MemoryDenyWriteExecute = true;
        ProtectKernelModules = true;
        ProtectKernelTunables = true;
        ProtectControlGroups = true;
        ProtectClock = true;
        ProtectHostname = true;
        ProtectKernelLogs = true;
        RestrictRealtime = true;
        SystemCallArchitectures = "native";
        CapabilityBoundingSet = "";
        AmbientCapabilities = "";
      };
    };

    systemd.timers.mktik-bkp = {
      description = "Run mktik-bkp on a schedule";
      wantedBy = [ "timers.target" ];
      timerConfig = {
        OnCalendar = cfg.schedule;
        Persistent = cfg.persistent;
        RandomizedDelaySec = cfg.randomizedDelay;
        Unit = "${unitName}.service";
      };
    };

    # Fail every nixos-rebuild with the tool's own error messages if
    # the rendered configuration is invalid. config-validate is
    # side-effect free: no secret file is read, no network is touched.
    system.checks = lib.optionals (cfg.configFile == null) [
      (pkgs.runCommand "${unitName}-config-validate"
        {
          nativeBuildInputs = [ cfg.package ];
        }
        ''
          mktik-bkp config-validate -c ${configFile} && touch $out
        ''
      )
    ];
  };
}
