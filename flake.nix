{
  description = "ratatosk - self-hosted NZB movie/series manager";

  # pins live in ./.tack (managed with `tack`), not in flake inputs
  outputs =
    { self, ... }@args:
    let
      inputs = (import ./.tack) {
        overrides = args.tackOverrides or { };
        flakeInputs = args;
      };
      inherit (inputs) nixpkgs;

      systems = [
        "x86_64-linux"
        "aarch64-linux"
        "x86_64-darwin"
        "aarch64-darwin"
      ];
      forAllSystems = f: nixpkgs.lib.genAttrs systems (system: f nixpkgs.legacyPackages.${system});
      version = "sha-" + (self.shortRev or self.dirtyShortRev or "dev");
    in
    {
      packages = forAllSystems (pkgs: {
        default = pkgs.callPackage ./nix/package.nix {
          src = self;
          inherit version;
        };
      });

      # services.ratatosk (see the docs: Install, NixOS)
      nixosModules.default = import ./nix/module.nix self;

      devShells = forAllSystems (pkgs: {
        default = pkgs.mkShell {
          packages = with pkgs; [
            go
            gopls
            gotools
            sqlc
            goose
            just
            air
            sqlite
            ko
            nodejs
            pnpm
          ];
          env.CGO_ENABLED = "0";
        };
      });
    };
}
