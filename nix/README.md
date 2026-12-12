# Nix support

The flake builds CLIProxyAPI from this checkout. It provides a package, a Go
development shell, and a module that selects this checkout's package for the
NixOS `services.cliproxyapi` service.

```sh
nix build .#cliproxyapi
nix develop
```

The package includes `share/cliproxyapi/config.example.yaml`. For standalone
use, run `nix run .#cliproxyapi -- --config ./config.yaml` from a writable
directory.

## NixOS service

The module uses the `services.cliproxyapi` options provided by Nixpkgs. Import it
and configure the service in your NixOS flake:

```nix
{
  inputs.cliproxyapi.url = "github:router-for-me/CLIProxyAPI";

  outputs = { nixpkgs, cliproxyapi, ... }: {
    nixosConfigurations.host = nixpkgs.lib.nixosSystem {
      system = "x86_64-linux";
      modules = [
        cliproxyapi.nixosModules.default
        {
          services.cliproxyapi = {
            enable = true;
            settings = {
              server.host = "127.0.0.1";
              access.api-keys = [ { _secret = "/run/secrets/cliproxyapi-api-key"; } ];
            };
          };
        }
      ];
    };
  };
}
```

Provide the secret file through your secret manager before starting the service.
Nixpkgs keeps writable state and OAuth credentials under `/var/lib/cliproxyapi`.
Run OAuth login commands with the same service account if you want credentials
saved there. The service listens on port 8317 by default; configure the NixOS
firewall separately when remote access is required.

The package build does not run Go's broad test suite. Run `go test ./...` in the
development shell when changing application code.
