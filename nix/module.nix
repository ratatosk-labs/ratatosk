# services.ratatosk: one systemd service, the config from Nix (settings) or a file of your own.
self:
{
  config,
  lib,
  pkgs,
  ...
}:
let
  cfg = config.services.ratatosk;
  yaml = pkgs.formats.yaml { };
in
{
  options.services.ratatosk = {
    enable = lib.mkEnableOption "ratatosk";

    package = lib.mkOption {
      type = lib.types.package;
      default = self.packages.${pkgs.stdenv.hostPlatform.system}.default;
      defaultText = lib.literalExpression "ratatosk.packages.\${system}.default";
      description = "The ratatosk package.";
    };

    settings = lib.mkOption {
      type = yaml.type;
      default = { };
      example = lib.literalExpression ''
        {
          server.publicURL = "https://ratatosk.example.com";
          indexers.list = [ { name = "main"; url = "https://indexer.example.com/api"; } ];
          clients = [ { name = "sab"; type = "sabnzbd"; url = "http://127.0.0.1:8080"; category.movie = "movies"; } ];
          paths = { downloads = "/srv/usenet"; roots.movie = "/srv/media/movies"; };
        }
      '';
      description = ''
        ratatosk.yaml as Nix: the same keys as the file. Ignored when configFile is set.
        Secrets do not go here (they would land in the Nix store): use environmentFile.
      '';
    };

    configFile = lib.mkOption {
      type = lib.types.path;
      default = yaml.generate "ratatosk.yaml" cfg.settings;
      defaultText = lib.literalMD "generated from `settings`";
      description = ''
        The config file. Point it at a file outside the Nix store (a string such as
        "/etc/ratatosk/ratatosk.yaml") to edit it in place: ratatosk reloads it within seconds.
      '';
    };

    dataDir = lib.mkOption {
      type = lib.types.str;
      default = "/var/lib/ratatosk";
      description = "Database, TRaSH cache and the UI background image.";
    };

    environmentFile = lib.mkOption {
      type = lib.types.nullOr lib.types.path;
      default = null;
      example = "/run/secrets/ratatosk.env";
      description = "Secrets as KEY=value lines, such as RATATOSK_INDEXER_MAIN_API_KEY.";
    };

    user = lib.mkOption {
      type = lib.types.str;
      default = "ratatosk";
      description = "User to run as. Created when left at the default.";
    };

    group = lib.mkOption {
      type = lib.types.str;
      default = "ratatosk";
      description = ''
        Group to run as. Created when left at the default. ratatosk hardlinks finished downloads
        into the library, so it needs write access to the download folder and the library roots:
        give them a group both it and the download client share, and set it here.
      '';
    };
  };

  config = lib.mkIf cfg.enable {
    users.users = lib.mkIf (cfg.user == "ratatosk") {
      ratatosk = {
        isSystemUser = true;
        inherit (cfg) group;
        home = cfg.dataDir;
      };
    };
    users.groups = lib.mkIf (cfg.group == "ratatosk") { ratatosk = { }; };

    systemd.tmpfiles.settings.ratatosk.${cfg.dataDir}.d = {
      inherit (cfg) user group;
      mode = "0750";
    };

    systemd.services.ratatosk = {
      description = "ratatosk";
      wantedBy = [ "multi-user.target" ];
      after = [ "network-online.target" ];
      wants = [ "network-online.target" ];
      # a changed generated config restarts the service; a file of your own is reloaded by ratatosk
      restartTriggers = lib.optional (lib.isDerivation cfg.configFile || lib.hasPrefix builtins.storeDir (toString cfg.configFile)) cfg.configFile;
      serviceConfig = {
        ExecStart = "${lib.getExe cfg.package} serve --config ${cfg.configFile} --data-dir ${cfg.dataDir}";
        EnvironmentFile = lib.mkIf (cfg.environmentFile != null) cfg.environmentFile;
        User = cfg.user;
        Group = cfg.group;
        Restart = "on-failure";
        # folders 0775, copied files 0664: the download client and media server share the group
        UMask = "0002";
        NoNewPrivileges = true;
        PrivateTmp = true;
        PrivateDevices = true;
        ProtectSystem = "full";
        ProtectClock = true;
        ProtectControlGroups = true;
        ProtectHostname = true;
        ProtectKernelLogs = true;
        ProtectKernelModules = true;
        ProtectKernelTunables = true;
        LockPersonality = true;
        RestrictNamespaces = true;
        RestrictRealtime = true;
        RestrictAddressFamilies = [
          "AF_INET"
          "AF_INET6"
          "AF_UNIX"
        ];
        SystemCallArchitectures = "native";
        CapabilityBoundingSet = "";
      };
    };
  };
}
