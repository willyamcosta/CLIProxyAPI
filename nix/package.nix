{ lib, buildGoModule, go_1_26 }:
buildGoModule.override { go = go_1_26; } {
  pname = "cliproxyapi";
  version = "dev";
  src = lib.cleanSource ./..;

  vendorHash = "sha256-WUbMD30d1CU1KWFey8dIG0K/lO4TCObiuDJowITRwk8=";
  subPackages = [ "cmd/server" ];
  ldflags = [
    "-s"
    "-w"
    "-X main.Version=dev"
  ];
  postInstall = ''
    mv "$out/bin/server" "$out/bin/cliproxyapi"
    install -Dm644 config.example.yaml "$out/share/cliproxyapi/config.example.yaml"
  '';
  doCheck = false;

  meta = {
    description = "Local API proxy for CLI OAuth accounts";
    homepage = "https://github.com/router-for-me/CLIProxyAPI";
    license = lib.licenses.mit;
    mainProgram = "cliproxyapi";
    platforms = lib.platforms.unix;
  };
}
