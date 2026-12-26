# The version is only written down in nix/package.nix.
VERSION := $(shell sed -n 's/^ *version = "\(.*\)";/\1/p' nix/package.nix)
COMMIT  := $(shell git rev-parse --short=7 HEAD)$(if $(shell git status --porcelain),-dirty)
PKG     := github.com/sstark/doener/internal/version
LDFLAGS := -X $(PKG).number=$(VERSION) -X $(PKG).commit=$(COMMIT)
ARCHS   := amd64 arm64

.PHONY: build test tag check-tag dist clean

build:
	go build -ldflags '$(LDFLAGS)' -o doener .

test:
	go vet ./...
	go test ./...

# Tags the current commit, only locally.
tag:
	@test -z "$$(git status --porcelain)" || { echo "commit your changes first"; exit 1; }
	git tag -s -a 'v$(VERSION)' -m 'doener $(VERSION)'

check-tag:
	@test -z "$$(git status --porcelain)" || { echo "commit your changes first"; exit 1; }
	@git tag --points-at HEAD | grep -qxF 'v$(VERSION)' || { echo "this commit is not tagged v$(VERSION)"; exit 1; }

# Static binaries for a release in dist/. Nothing is uploaded.
dist: check-tag test
	rm -rf dist
	set -e; for arch in $(ARCHS); do \
		dir=doener-$(VERSION)-linux-$$arch; \
		mkdir -p dist/$$dir; \
		CGO_ENABLED=0 GOOS=linux GOARCH=$$arch go build -trimpath -ldflags '-s -w $(LDFLAGS)' -o dist/$$dir/doener .; \
		cp README.md LICENSE internal/config/example.toml dist/$$dir/; \
		tar -C dist --sort=name --owner=0 --group=0 --numeric-owner --mtime="@$$(git log -1 --format=%ct)" -czf dist/$$dir.tar.gz $$dir; \
		rm -r dist/$$dir; \
	done
	cd dist && sha256sum *.tar.gz > SHA256SUMS

clean:
	rm -rf dist doener
