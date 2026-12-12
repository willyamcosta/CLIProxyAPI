{ self }:
{ pkgs, ... }:
{
  services.cliproxyapi.package = self.packages.${pkgs.stdenv.hostPlatform.system}.default;
}
