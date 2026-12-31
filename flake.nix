{
    description = "doener archives DVDs, Blu-rays and audio CDs, unattended";

    inputs.nixpkgs.url = "nixpkgs/nixos-26.11";

    outputs =
        { self, nixpkgs }:
        let
            systems = [
                "x86_64-linux"
                "aarch64-linux"
            ];
            forAll = f: nixpkgs.lib.genAttrs systems (system: f nixpkgs.legacyPackages.${system});
        in
        {
            packages = forAll (pkgs: {
                default = pkgs.callPackage ./nix/package.nix {
                    # A flake knows its commit, but not the tag
                    rev = self.shortRev or self.dirtyShortRev or "";
                };
            });

            homeManagerModules.default = import ./nix/home-manager.nix self;
            homeModules.default = self.homeManagerModules.default;

            devShells = forAll (pkgs: {
                default = pkgs.mkShell {
                    packages = with pkgs; [
                        # HandBrake loads the NVIDIA driver at runtime and doesn't look in
                        # /run/opengl-driver itself. Without it the nvenc encoders are missing.
                        (symlinkJoin {
                            name = "handbrake-nvenc";
                            paths = [ handbrake ];
                            nativeBuildInputs = [ makeWrapper ];
                            postBuild = ''
                                wrapProgram $out/bin/HandBrakeCLI \
                                    --suffix LD_LIBRARY_PATH : /run/opengl-driver/lib
                            '';
                        })
                        go
                        gopls
                        ffmpeg
                        flac
                        cdparanoia
                        chromaprint
                        (tesseract.override { enableLanguages = [ "eng" ]; })
                        nfpm
                        qemu_kvm
                        xorriso
                        python3
                    ];
                };
            });

            formatter = forAll (pkgs: pkgs.nixfmt);
        };
}
