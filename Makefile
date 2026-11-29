APP := apps/mobile
BACKEND := apps/backend
FLUTTER := cd $(APP) && fvm flutter
DART := cd $(APP) && fvm dart
PG_BIN := $(shell if [ -d /opt/homebrew/opt/postgresql@17/bin ]; then echo /opt/homebrew/opt/postgresql@17/bin/; elif [ -d /usr/local/opt/postgresql@17/bin ]; then echo /usr/local/opt/postgresql@17/bin/; fi)
CREATEDB := $(PG_BIN)createdb
DATABASE_URL ?= postgres://localhost:5432/mibu_dev?sslmode=disable
TEST_DATABASE_URL ?= postgres://localhost:5432/mibu_test?sslmode=disable

.PHONY: help get gen watch l10n run run-android fresh reset dev release dev-android release-android apk profile test analyze format check clean db-create backend-run backend-test backend-gen backend-migrate backend-lint

help: ## list commands
	@grep -E '^[a-z0-9-]+:.*## ' $(MAKEFILE_LIST) | awk -F ':.*## ' '{printf "  %-16s %s\n", $$1, $$2}'

get: ## pub get
	$(FLUTTER) pub get

gen: ## drift codegen (build_runner)
	$(DART) run build_runner build

watch: ## drift codegen in watch mode
	$(DART) run build_runner watch

l10n: ## regenerate AppLocalizations from app_id.arb
	$(FLUTTER) gen-l10n

run: ## run on iOS in debug (d=<id>, f=dev for mibu dev, seed=demo|fixture|none)
	$(FLUTTER) run $(if $(f),--flavor $(f)) $(if $(d),-d $(d)) $(if $(seed),--dart-define=MIBU_SEED=$(seed))

run-android: ## run on Android in debug (d=<id>, f=dev for mibu dev, default prod)
	$(FLUTTER) run --flavor $(or $(f),prod) $(if $(d),-d $(d)) $(if $(seed),--dart-define=MIBU_SEED=$(seed))

release: ## install release build of mibu on iPhone (real data, own signing), main only (d=<id>)
	@test "$$(git rev-parse --abbrev-ref HEAD)" = main || { echo "make release cuma dari main (app mibu, data asli). Fitur: make dev"; exit 1; }
	$(FLUTTER) run --release $(if $(d),-d $(d))

dev: ## install release build of mibu dev on iPhone (own data), any branch (d=<id>)
	$(FLUTTER) run --release --flavor dev $(if $(d),-d $(d))

release-android: ## install release build of mibu on Android, main only (d=<id>)
	@test "$$(git rev-parse --abbrev-ref HEAD)" = main || { echo "make release-android cuma dari main (app mibu, data asli). Fitur: make dev-android"; exit 1; }
	$(FLUTTER) run --release --flavor prod $(if $(d),-d $(d))

dev-android: ## install release build of mibu dev on Android (own data), any branch (d=<id>)
	$(FLUTTER) run --release --flavor dev $(if $(d),-d $(d))

apk: ## build release APK of mibu (prod) for sideload, main only
	@test "$$(git rev-parse --abbrev-ref HEAD)" = main || { echo "make apk cuma dari main (app mibu, data asli)"; exit 1; }
	$(FLUTTER) build apk --release --flavor prod
	@echo "APK: $(APP)/build/app/outputs/flutter-apk/app-prod-release.apk"

fresh: ## run as a brand-new install: wipes data each launch → onboarding → 01.4 atur awal
	$(FLUTTER) run $(if $(f),--flavor $(f)) $(if $(d),-d $(d)) --dart-define=MIBU_SEED=none --dart-define=MIBU_RESET=true

reset: ## run with data wiped + re-seeded each launch (seed=demo|fixture, default demo)
	$(FLUTTER) run $(if $(f),--flavor $(f)) $(if $(d),-d $(d)) --dart-define=MIBU_SEED=$(or $(seed),demo) --dart-define=MIBU_RESET=true

profile: ## run app in profile mode, real perf (pass device: make profile d=<id>)
	$(FLUTTER) run --profile $(if $(d),-d $(d))

test: ## run tests, 30s cap per test so a hang fails fast (one file: make test t=test/data)
	$(FLUTTER) test --timeout 30s $(t)

analyze: ## static analysis
	$(FLUTTER) analyze

format: ## dart format lib + test
	$(DART) format lib test

check: format analyze test backend-lint backend-test ## format, analyze, test (mobile + backend)

clean: ## flutter clean + pub get
	$(FLUTTER) clean && fvm flutter pub get

db-create: ## create mibu_dev and mibu_test on local PostgreSQL 17
	@for db in mibu_dev mibu_test; do \
		out=$$($(CREATEDB) "$$db" 2>&1) || case "$$out" in \
			*"already exists"*) ;; \
			*) echo "$$out" >&2; exit 1 ;; \
		esac; \
	done

backend-run: ## run Go API server (DATABASE_URL, PORT)
	cd $(BACKEND) && DATABASE_URL="$(DATABASE_URL)" go run ./cmd/api

backend-test: ## run Go backend tests
	cd $(BACKEND) && TEST_DATABASE_URL="$(TEST_DATABASE_URL)" go test -race ./...

backend-gen: ## run sqlc codegen for Go backend
	cd $(BACKEND) && go tool sqlc generate

backend-migrate: ## run goose migrations up against DATABASE_URL
	cd $(BACKEND) && go tool goose -dir internal/db/migrations postgres "$(DATABASE_URL)" up

backend-lint: ## check gofmt, go vet, and golangci-lint on Go backend
	@cd $(BACKEND) && unformatted=$$(gofmt -l .); if [ -n "$$unformatted" ]; then echo "gofmt needed:"; echo "$$unformatted"; exit 1; fi
	cd $(BACKEND) && go vet ./...
	cd $(BACKEND) && golangci-lint run ./...
