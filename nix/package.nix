# The ratatosk binary with its web UI embedded (web/dist/app, go:embed).
{
  lib,
  stdenvNoCC,
  buildGoModule,
  nodejs,
  pnpm,
  pnpmConfigHook,
  fetchPnpmDeps,
  src,
  version,
}:
let
  web = stdenvNoCC.mkDerivation (finalAttrs: {
    pname = "ratatosk-web";
    inherit version;
    src = "${src}/web";
    nativeBuildInputs = [
      nodejs
      pnpm
      pnpmConfigHook
    ];
    pnpmDeps = fetchPnpmDeps {
      inherit (finalAttrs) pname version src;
      fetcherVersion = 5;
      hash = "sha256-R11uY5nBZYZq0S9d3j9F7NwUXaapAUmK2KFB1TBSJFQ=";
    };
    buildPhase = ''
      runHook preBuild
      pnpm build
      runHook postBuild
    '';
    installPhase = ''
      runHook preInstall
      cp -r dist/app $out
      runHook postInstall
    '';
  });
in
buildGoModule {
  pname = "ratatosk";
  inherit version src;
  vendorHash = "sha256-aF8jmYsH//eVyHfxx/lkYvXl94+/kLhIPY5NDZ7+Zs4=";
  overrideModAttrs = old: {
    env = (old.env or { }) // {
      GOWORK = "off";
    };
  };
  subPackages = [ "cmd/ratatosk" ];
  env = {
    CGO_ENABLED = "0";
    GOWORK = "off"; # a local go.work (yggdrasil checkout) is not part of the build
  };
  preBuild = ''
    rm -rf web/dist/app
    cp -r ${web} web/dist/app
  '';
  ldflags = [
    "-s"
    "-w"
    "-X main.version=${version}"
  ];
  passthru = { inherit web; };
  meta = {
    description = "Self-hosted movie and series manager for usenet, scored with TRaSH Guides";
    license = lib.licenses.gpl3Only;
    mainProgram = "ratatosk";
  };
}
