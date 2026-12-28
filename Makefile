# The version is only written down in nix/package.nix.
VERSION := $(shell sed -n 's/^ *version = "\(.*\)";/\1/p' nix/package.nix)
COMMIT  := $(shell git rev-parse --short=7 HEAD)$(if $(shell git status --porcelain),-dirty)
PKG     := github.com/sstark/doener/internal/version
LDFLAGS := -X $(PKG).number=$(VERSION) -X $(PKG).commit=$(COMMIT)
ARCHS   := amd64 arm64
DEB     := dist/doener_$(VERSION)_amd64.deb
RPM     := dist/doener-$(VERSION)-1.x86_64.rpm

.PHONY: build test deb rpm test-deb test-rpm tag check-tag dist clean

build:
	go build -ldflags '$(LDFLAGS)' -o doener .

test:
	go vet ./...
	go test ./...

# The packages. Need nfpm, which is in "nix develop".
deb:
	$(call package,$(VERSION),$(DEB))

rpm:
	$(call package,$(VERSION),$(RPM))

# $(call package,version,file)
define package
	rm -rf build/package
	mkdir -p build/package dist
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags '-s -w -X $(PKG).number=$(1) -X $(PKG).commit=$(COMMIT)' -o build/package/doener .
	set -e; for sh in bash zsh fish; do HOME=$(CURDIR)/build/package build/package/doener completion $$sh > build/package/doener.$$sh; done
	sed -e '/^# Example of/,/^# The home-manager/d' -e '/^# Where the binary/d' -e 's|%h/.local/bin/doener|/usr/bin/doener|' contrib/doener.service > build/package/doener.service
	ARCH=amd64 VERSION=$(1) nfpm package --config contrib/package/nfpm.yaml --packager $(patsubst .%,%,$(suffix $(2))) --target $(2)
endef

# Test the package that is in dist/, without building it again. Need Docker.
test-deb:
	$(call test-package,$(DEB),debian:13 ubuntu:26.04)

test-rpm:
	$(call test-package,$(RPM),fedora:latest)

# $(call test-package,file,images)
define test-package
	@test -f $(1) || { echo "$(1) is missing, build it first"; exit 1; }
	mkdir -p build/test
	$(call package,0.0.1,build/test/old$(suffix $(1)))
	cp $(1) build/test/doener$(suffix $(1))
	cp contrib/package/test.sh build/test/
	set -e; for p in engine media; do CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go test -c -o build/test/$$p.test ./internal/$$p; done
	set -e; for image in $(2); do \
		echo "=== $$image"; \
		docker run --rm -v $(CURDIR)/build/test:/t:ro $$image /t/test.sh $(VERSION); \
	done
endef

# Tags the current commit, only locally.
tag:
	@test -z "$$(git status --porcelain)" || { echo "commit your changes first"; exit 1; }
	git tag -s -a 'v$(VERSION)' -m 'doener $(VERSION)'

check-tag:
	@test -z "$$(git status --porcelain)" || { echo "commit your changes first"; exit 1; }
	@git tag --points-at HEAD | grep -qxF 'v$(VERSION)' || { echo "this commit is not tagged v$(VERSION)"; exit 1; }

# Static binaries and the packages for a release in dist/. Nothing is uploaded.
dist: check-tag test
	rm -rf dist
	set -e; for arch in $(ARCHS); do \
		dir=doener-$(VERSION)-linux-$$arch; \
		mkdir -p dist/$$dir; \
		CGO_ENABLED=0 GOOS=linux GOARCH=$$arch go build -trimpath -ldflags '-s -w $(LDFLAGS)' -o dist/$$dir/doener .; \
		cp README.md OVERVIEW.md LICENSE internal/config/example.toml contrib/install-makemkv.sh dist/$$dir/; \
		tar -C dist --sort=name --owner=0 --group=0 --numeric-owner --mtime="@$$(git log -1 --format=%ct)" -czf dist/$$dir.tar.gz $$dir; \
		rm -r dist/$$dir; \
	done
	$(MAKE) deb rpm
	$(MAKE) test-deb test-rpm
	cd dist && sha256sum *.tar.gz *.deb *.rpm > SHA256SUMS

clean:
	rm -rf dist build doener
