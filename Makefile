# The version is only written down in nix/package.nix.
VERSION := $(shell sed -n 's/^ *version = "\(.*\)";/\1/p' nix/package.nix)
COMMIT  := $(shell git rev-parse --short=7 HEAD)$(if $(shell git status --porcelain),-dirty)
PKG     := github.com/sstark/doener/internal/version
LDFLAGS := -X $(PKG).number=$(VERSION) -X $(PKG).commit=$(COMMIT)
ARCHS   := amd64 arm64
DEB     := dist/doener_$(VERSION)_amd64.deb
# What the package is tested with
IMAGES  := debian:13 ubuntu:26.04

.PHONY: build test deb test-deb tag check-tag dist clean

build:
	go build -ldflags '$(LDFLAGS)' -o doener .

test:
	go vet ./...
	go test ./...

# The Debian package. Needs nfpm, which is in "nix develop".
deb:
	$(call package,$(VERSION),$(DEB))

# $(call package,version,file)
define package
	rm -rf build/deb
	mkdir -p build/deb dist
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags '-s -w -X $(PKG).number=$(1) -X $(PKG).commit=$(COMMIT)' -o build/deb/doener .
	set -e; for sh in bash zsh fish; do HOME=$(CURDIR)/build/deb build/deb/doener completion $$sh > build/deb/doener.$$sh; done
	sed -e '/^# Example of/,/^# The home-manager/d' -e '/^# Where the binary/d' -e 's|%h/.local/bin/doener|/usr/bin/doener|' contrib/doener.service > build/deb/doener.service
	ARCH=amd64 DEB_VERSION=$(1) nfpm package --config contrib/deb/nfpm.yaml --packager deb --target $(2)
endef

# Tests the package that is in dist/, without building it again. Needs Docker.
test-deb:
	@test -f $(DEB) || { echo "run make deb first"; exit 1; }
	mkdir -p build/test
	$(call package,0.0.1,build/test/old.deb)
	cp $(DEB) build/test/doener.deb
	cp contrib/deb/test.sh build/test/
	set -e; for p in engine media; do CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go test -c -o build/test/$$p.test ./internal/$$p; done
	set -e; for image in $(IMAGES); do \
		echo "=== $$image"; \
		docker run --rm -v $(CURDIR)/build/test:/t:ro $$image /t/test.sh $(VERSION); \
	done

# Tags the current commit, only locally.
tag:
	@test -z "$$(git status --porcelain)" || { echo "commit your changes first"; exit 1; }
	git tag -s -a 'v$(VERSION)' -m 'doener $(VERSION)'

check-tag:
	@test -z "$$(git status --porcelain)" || { echo "commit your changes first"; exit 1; }
	@git tag --points-at HEAD | grep -qxF 'v$(VERSION)' || { echo "this commit is not tagged v$(VERSION)"; exit 1; }

# Static binaries and the package for a release in dist/. Nothing is uploaded.
dist: check-tag test
	rm -rf dist
	set -e; for arch in $(ARCHS); do \
		dir=doener-$(VERSION)-linux-$$arch; \
		mkdir -p dist/$$dir; \
		CGO_ENABLED=0 GOOS=linux GOARCH=$$arch go build -trimpath -ldflags '-s -w $(LDFLAGS)' -o dist/$$dir/doener .; \
		cp README.md LICENSE internal/config/example.toml contrib/install-makemkv.sh dist/$$dir/; \
		tar -C dist --sort=name --owner=0 --group=0 --numeric-owner --mtime="@$$(git log -1 --format=%ct)" -czf dist/$$dir.tar.gz $$dir; \
		rm -r dist/$$dir; \
	done
	$(MAKE) deb
	$(MAKE) test-deb
	cd dist && sha256sum *.tar.gz *.deb > SHA256SUMS

clean:
	rm -rf dist build doener
