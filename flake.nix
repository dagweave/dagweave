{
  description = "Visual workflow builder for Argo Workflows: dev shell";

  inputs.nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";

  outputs = { self, nixpkgs }:
    let
      # Only `make flake-check` evaluates the aarch64 shell.
      systems = [ "x86_64-linux" "aarch64-linux" ];
      forAllSystems = f: nixpkgs.lib.genAttrs systems (system: f nixpkgs.legacyPackages.${system});
    in {
      devShells = forAllSystems (pkgs: {
        default = pkgs.mkShell {
          packages = [
            pkgs.go
            pkgs.gopls
            pkgs.gotools
            pkgs.nodejs_22
            # The build entrypoint: every gate in this repo is a make target.
            pkgs.gnumake
            pkgs.git
            pkgs.shellcheck
            # The release chart script and its test package and render the chart.
            pkgs.kubernetes-helm
            # make demo: a local cluster to run the stack on.
            pkgs.k3d
            pkgs.kubectl
            pkgs.openssl
            pkgs.buf
            pkgs.protoc-gen-go
            pkgs.protoc-gen-connect-go
          ];
        };
      });
    };
}
