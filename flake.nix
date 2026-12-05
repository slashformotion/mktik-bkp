{
  description = "mktik-bkp: a one-shot MikroTik RouterOS configuration backup utility";

  inputs = {
    nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";
    flake-utils.url = "github:numtide/flake-utils";
  };

  outputs =
    {
      self,
      nixpkgs,
      flake-utils,
    }:
    flake-utils.lib.eachDefaultSystem (
      system:
      let
        pkgs = nixpkgs.legacyPackages.${system};
        mktik-bkp = pkgs.callPackage ./package.nix { };
      in
      {
        packages = {
          mktik-bkp = mktik-bkp;
          default = mktik-bkp;
        };

        apps.default = {
          type = "app";
          program = "${mktik-bkp}/bin/mktik-bkp";
        };

        devShells.default = pkgs.mkShell {
          name = "mktik-bkp-dev-shell";
          buildInputs = with pkgs; [
            # Go toolchain & friends
            go
            gopls
            gofumpt
            gotools # goimports and friends
            delve # debugger

            # Tests / CI helpers
            gotestsum

            # The Makefile
            gnumake

            # The flake itself
            nixfmt

            # Handy for a backup tool
            openssh
          ];

          shellHook = ''
            export CGO_ENABLED=0
          '';
        };

        # Formatter for `nix fmt`: nixfmt only accepts files, so wrap
        # it to expand directories (the default `nix fmt .` invocation)
        # into the .nix files they contain.
        formatter = pkgs.writeShellApplication {
          name = "nixfmt";
          runtimeInputs = [ pkgs.nixfmt ];
          text = ''
            args=()
            for arg in "$@"; do
              if [ -d "$arg" ]; then
                mapfile -t args < <(find "$arg" -name '*.nix' -type f)
              else
                args+=("$arg")
              fi
            done
            if [ ''${#args[@]} -eq 0 ]; then
              args=(".")
              mapfile -t args < <(find . -name '*.nix' -type f)
            fi
            exec nixfmt "''${args[@]}"
          '';
        };
      }
    )
    # Top-level outputs, outside eachDefaultSystem: they do not depend
    # on the host system.
    // {
      nixosModules.default = import ./nixos/module.nix;
      nixosModules.mktik-bkp = self.nixosModules.default;
    };
}
