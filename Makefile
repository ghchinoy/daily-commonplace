BINARY          := bin/commonplace
GCP_PROJECT     ?= $(shell gcloud config get-value project 2>/dev/null)
GCP_REGION      ?= us-central1
JOB_NAME        ?= daily-commonplace
MAILER_PROVIDER ?= smtp
GEMINI_AUTH     ?= vertex
VERTEX_LOCATION ?= global
TIMEZONE        ?= America/Denver
SCHEDULER_CRON  ?= 0 7 * * *
IMAGE           ?= $(GCP_REGION)-docker.pkg.dev/$(GCP_PROJECT)/commonplace/$(JOB_NAME):latest

.PHONY: build test serve job-dryrun docker-build sync-secrets deploy-job run-job clean

build:
	go build -o $(BINARY) ./cmd/commonplace

test:
	go test -v -race ./...

serve: build
	./$(BINARY) serve

job-dryrun: build
	./$(BINARY) job --dry-run

docker-build:
	docker build -t $(IMAGE) .

sync-secrets:
	GCP_PROJECT=$(GCP_PROJECT) MAILER_PROVIDER=$(MAILER_PROVIDER) GEMINI_AUTH=$(GEMINI_AUTH) ./deploy/sync-secrets.sh

deploy-job:
	GCP_PROJECT=$(GCP_PROJECT) GCP_REGION=$(GCP_REGION) JOB_NAME=$(JOB_NAME) MAILER_PROVIDER=$(MAILER_PROVIDER) GEMINI_AUTH=$(GEMINI_AUTH) VERTEX_LOCATION=$(VERTEX_LOCATION) TIMEZONE=$(TIMEZONE) SCHEDULER_CRON="$(SCHEDULER_CRON)" ./deploy/deploy-cloud-run-job.sh

run-job:
	gcloud run jobs execute $(JOB_NAME) --project=$(GCP_PROJECT) --region=$(GCP_REGION) --wait

clean:
	rm -rf bin out
