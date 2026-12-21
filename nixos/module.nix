{
  lib,
  pkgs,
  config,
  ...
}:

let
  cfg = config.services.mktik-bkp;

  format = pkgs.formats.toml { };

  credentialDir = "/run/credentials/mktik-bkp.service";

  credName = r: kind: "${r.name}.${kind}";

  hasSecrets = r: lib.isString (r.name or null) && lib.isString (r.ssh_key_file or null);

  hasPassphrase = r: lib.isString (r.passphrase_file or null) && r.passphrase_file != "";

  # One "name:file" entry per secret; the source files are read by
  # systemd as root and never by the service itself.
  routerCredentials = lib.concatMap (
    r:
    lib.optionals (hasSecrets r) (
      [ "${credName r "ssh-key"}:${r.ssh_key_file}" ]
      ++ lib.optionals (hasPassphrase r) [ "${credName r "passphrase"}:${r.passphrase_file}" ]
    )
  ) routers;

  loadCredentials =
    routerCredentials
    ++ lib.optionals (cfg.knownHostsFile != null) [
      "known-hosts:${cfg.knownHostsFile}"
    ];

  routersWithCredentials = map (
    r:
    if hasSecrets r then
      r
      // {
        ssh_key_file = "${credentialDir}/${credName r "ssh-key"}";
      }
      // lib.optionalAttrs (hasPassphrase r) {
        passphrase_file = "${credentialDir}/${credName r "passphrase"}";
      }
    else
      r
  ) routers;

  configFile =
    if cfg.configFile != null then
      cfg.configFile
    else
      let
        settings = cfg.settings // {
          routers = routersWithCredentials;
        };
      in
      # When knownHostsFile is a systemd credential, point the tool at
      # the credential path rather than the (likely root-only) source.
      if cfg.knownHostsFile != null then
        format.generate "mktik-bkp.toml" (
          settings
          // {
            backup = (cfg.settings.backup or { }) // {
              known_hosts = "${credentialDir}/known-hosts";
            };
          }
        )
      else
        format.generate "mktik-bkp.toml" settings;

  # Every [[routers]] entry. Guarded so that a non-list value reaches
  # the first assertion below instead of a cryptic type error.
  routers = if lib.isList (cfg.settings.routers or [ ]) then cfg.settings.routers or [ ] else [ ];

  routerNames = map (r: r.name or null) routers;

  outputDirs = map (r: r.output_dir) routers;

  readWritePaths = map (d: "-${d}") outputDirs;

  # Required string fields on every [[routers]] entry, mirroring
  # internal/config. Only the cheap structural rules are checked here;
  # everything else is validated by `config-validate` at rebuild time.
  requiredRouterFields = [
    "name"
    "host"
    "user"
    "output_dir"
    "ssh_key_file"
  ];

  routerAssertions = lib.imap0 (
    i: r:
    map (field: {
      assertion = lib.isString (r.${field} or null);
      message = "services.mktik-bkp: settings.routers[${toString i}] is missing the required string field '${field}'.";
    }) requiredRouterFields
  ) routers;

  assertions = [
    {
      assertion = cfg.configFile != null || routers != [ ];
      message = "services.mktik-bkp: no routers defined: settings.routers must contain at least one router attribute set (each with name, host, user, output_dir, ssh_key_file), or set configFile to use your own configuration file.";
    }
    {
      assertion =
        cfg.knownHostsFile == null
        || !(lib.isAttrs (cfg.settings.backup or null))
        || !(cfg.settings.backup ? known_hosts);
      message = "services.mktik-bkp: settings.backup.known_hosts and knownHostsFile are mutually exclusive: use knownHostsFile for a secret file loaded as a credential, or settings.backup.known_hosts for a file the service user can already read.";
    }
    {
      assertion =
        cfg.configFile != null
        || lib.all (
          k:
          lib.elem k [
            "routers"
            "backup"
          ]
        ) (lib.attrNames cfg.settings);
      message =
        let
          unexpected = lib.filter (
            k:
            !lib.elem k [
              "routers"
              "backup"
            ]
          ) (lib.attrNames cfg.settings);
        in
        "services.mktik-bkp: unexpected top-level setting(s) ${
          lib.concatMapStringsSep ", " (k: "'${k}'") unexpected
        }: only 'routers' and 'backup' are valid at the top level. Backup-wide options belong under 'backup', e.g. 'backup.known_hosts' and 'backup.show_sensitive' — a top-level 'known_hosts' or 'show_sensitive' would be silently ignored by the TOML renderer.";
    }
    {
      assertion = lib.length (lib.unique routerNames) == lib.length routerNames;
      message = "services.mktik-bkp: duplicate router name in settings.routers: names must be unique.";
    }
    {
      assertion = lib.length (lib.unique outputDirs) == lib.length outputDirs;
      message = "services.mktik-bkp: duplicate output_dir in settings.routers: each router needs its own directory, or rotation would prune across routers.";
    }
  ]
  ++ lib.flatten routerAssertions;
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
        Use this configuration file instead of rendering one from
        {option}`settings`. The file must exist at runtime; only its
        path is managed by the module. The `system.check` validation
        and the derived `ReadWritePaths` are skipped when a custom
        file is used.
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
        the service runs as a `DynamicUser`. Set this instead of
        {option}`settings.backup.known_hosts` when the file is a
        secret; the two must not be combined.
      '';
    };

    settings = lib.mkOption {
      type = format.type;
      default = { };
      description = ''
        The mktik-bkp configuration, rendered to a TOML file. It must
        contain no secret values, only paths to files that contain
        them, e.g. the secrets managed by sops-nix or agenix:

        { routers = [ { name = "home-rbx"; host = "192.168.88.1"; user = "backup"; output_dir = "/var/lib/mktik-bkp/home-rbx"; ssh_key_file = "/run/secrets/mktik-bkp/home-rbx"; } ]; backup.keep = 10; }
      '';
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

        # Hardening. ReadWritePaths covers every output_dir from the
        # rendered config; the tool creates the directories themselves
        # with mode 0700.
        DynamicUser = true;
        StateDirectory = "mktik-bkp";
        ReadWritePaths = readWritePaths;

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
        Unit = "mktik-bkp.service";
      };
    };

    # Fail every nixos-rebuild with the tool's own error messages if the
    # rendered configuration is invalid. config-validate is
    # side-effect free: no secret file is read, no network is touched.
    system.checks = lib.optionals (cfg.configFile == null) [
      (pkgs.runCommand "mktik-bkp-config-validate"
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
