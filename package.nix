{
  lib,
  buildGoModule,
}:

buildGoModule rec {
  pname = "mktik-bkp";
  version = "0.1.0";

  src = lib.cleanSource ./.;

  vendorHash = "sha256-1J2sGRbaus/bJvE7KLB5uVp/AUKYxsq3mZfn7nC3ih8=";

  subPackages = [ "cmd/mktik-bkp" ];

  ldflags = [
    "-s"
    "-w"
    "-X"
    "main.version=${version}"
  ];

  postInstall = ''
    # Install the manual pages with @VERSION@ substituted. nixpkgs'
    # fixup phase compresses man pages automatically.
    install -Dm644 docs/mktik-bkp.1     $out/share/man/man1/mktik-bkp.1
    install -Dm644 docs/mktik-bkp.toml.5 $out/share/man/man5/mktik-bkp.toml.5
    substituteInPlace $out/share/man/man1/mktik-bkp.1 \
      --replace-fail @VERSION@ "${version}"
    substituteInPlace $out/share/man/man5/mktik-bkp.toml.5 \
      --replace-fail @VERSION@ "${version}"
  '';

  meta = with lib; {
    description = "One-shot MikroTik RouterOS configuration backup utility";
    longDescription = ''
      mktik-bkp backs up MikroTik RouterOS configurations over SSH and
      keeps a configurable number of generations on disk. It reads a TOML
      configuration file containing no secret values (only paths to files
      that contain them), runs `export` on each router and prunes old
      backups. It is meant to be driven by a systemd timer, not run as a
      daemon.
    '';
    homepage = "https://github.com/slashformotion/mktik-bkp";
    license = licenses.asl20;
    mainProgram = "mktik-bkp";
    maintainers = with maintainers; [ slashformotion ];
    platforms = platforms.unix;
  };
}
