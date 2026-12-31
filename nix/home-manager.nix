# home-manager module. Example with sops-nix:
#
#   sops.secrets = {
#       makemkv-key = { };
#       tmdb-api-key = { };
#       fanart-api-key = { };
#   };
#   programs.doener = {
#       enable = true;
#       service.enable = true;
#       secrets = {
#           makemkvKeyFile = config.sops.secrets.makemkv-key.path;
#           tmdbKeyFile = config.sops.secrets.tmdb-api-key.path;
#           fanartKeyFile = config.sops.secrets.fanart-api-key.path;
#       };
#       settings.library.movies = "/path/to/movies";
#   };
#
# Only the paths of the secrets end up in the Nix store, never their content.
self:
{
    config,
    lib,
    pkgs,
    ...
}:
let
    cfg = config.programs.doener;
    toml = pkgs.formats.toml { };

    secret =
        what:
        lib.mkOption {
            type = lib.types.nullOr lib.types.str;
            default = null;
            example = lib.literalExpression "config.sops.secrets.my-secret.path";
            description = "File that contains nothing but the ${what}.";
        };

    fromSecrets = lib.filterAttrsRecursive (_: v: v != null) {
        makemkv.key_file = cfg.secrets.makemkvKeyFile;
        tmdb.api_key_file = cfg.secrets.tmdbKeyFile;
        fanart.api_key_file = cfg.secrets.fanartKeyFile;
        acoustid.user_key_file = cfg.secrets.acoustidUserKeyFile;
        jellyfin.api_key_file = cfg.secrets.jellyfinKeyFile;
        audiobookshelf.api_key_file = cfg.secrets.audiobookshelfKeyFile;
    };

    configFile = toml.generate "doener.toml" (lib.recursiveUpdate fromSecrets cfg.settings);
in
{
    options.programs.doener = {
        enable = lib.mkEnableOption "doener, which archives DVDs, Blu-rays and audio CDs";

        package = lib.mkOption {
            type = lib.types.package;
            default = self.packages.${pkgs.stdenv.hostPlatform.system}.default;
            defaultText = lib.literalExpression "doener.packages.\${system}.default";
            description = ''
                The doener package. makemkvcon and HandBrakeCLI are taken from
                the PATH. To get them from nixpkgs (MakeMKV is unfree), use
                `pkgs.callPackage "''${doener}/nix/package.nix" { withMakemkv = true; withHandbrake = true; }`.
            '';
        };

        settings = lib.mkOption {
            inherit (toml) type;
            default = { };
            example = {
                staging_dir = "/data/ripping";
                library.movies = "/mnt/video/movies";
                encode.quality_hd = 21;
            };
            description = ''
                Contents of config.toml. See `internal/config/example.toml` for
                all settings and their defaults. Don't put keys here, they would
                be readable in the Nix store; use `secrets`.
            '';
        };

        secrets = {
            makemkvKeyFile = secret "MakeMKV registration key";
            tmdbKeyFile = secret "TMDB API key";
            fanartKeyFile = secret "personal fanart.tv API key";
            acoustidUserKeyFile = secret "AcoustID user key";
            jellyfinKeyFile = secret "Jellyfin API key";
            audiobookshelfKeyFile = secret "Audiobookshelf API key";
        };

        service = {
            enable = lib.mkEnableOption "the user service that waits for discs all the time";

            path = lib.mkOption {
                type = lib.types.listOf lib.types.str;
                default = [
                    "${config.home.profileDirectory}/bin"
                    "/run/wrappers/bin"
                    "/run/current-system/sw/bin"
                    "/usr/local/bin"
                    "/usr/bin"
                    "/bin"
                ];
                description = "Where the service looks for makemkvcon, HandBrakeCLI and the notify command.";
            };
        };
    };

    config = lib.mkIf cfg.enable {
        assertions = [
            {
                assertion =
                    !(
                        cfg.settings ? tmdb.api_key
                        || cfg.settings ? fanart.api_key
                        || cfg.settings ? jellyfin.api_key
                        || cfg.settings ? audiobookshelf.api_key
                    );
                message = "programs.doener.settings: API keys would end up in the Nix store, use programs.doener.secrets.";
            }
        ];

        home.packages = [ cfg.package ];

        xdg.configFile."doener/config.toml".source = configFile;

        systemd.user.services.doener = lib.mkIf cfg.service.enable {
            Unit = {
                Description = "doener disc archiver";
                # Harmless if sops-nix isn't used
                After = [ "sops-nix.service" ];
                Wants = [ "sops-nix.service" ];
                X-Restart-Triggers = [ "${configFile}" ];
            };
            Service = {
                ExecStart = "${lib.getExe cfg.package} run";
                Environment = [ "PATH=${lib.concatStringsSep ":" cfg.service.path}" ];
                Restart = "on-failure";
                RestartSec = 60;
                Nice = 10;
            };
            Install.WantedBy = [ "default.target" ];
        };
    };
}
