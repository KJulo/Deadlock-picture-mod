# Security and cost: GCP deployment, container and CI

The API is public and unauthenticated on Cloud Run. Anyone can call it, including bots. This page
covers what an abusive caller can cost us, what caps that cost, and how the deploy is locked down.
Scripts: `backend/deploy/setup-gcp.sh` (one time), `backend/deploy/deploy.sh` (every release),
`backend/deploy/setup-killswitch.sh` (optional, recommended).

> Prices below are approximate list prices for us-central1 (Tier 1) in late 2026. They change, so
> check the Cloud Run, networking, logging and Cloud Armor pricing pages before relying on them.
> The point of the math is the *order of magnitude* and *which knob caps what*.

## 1. What a bad actor can make us pay, and what caps it

| Cost line | Price (approx.) | Monthly free tier | Capped by | Worst case if attacked 24/7 |
|---|---|---|---|---|
| Cloud Run CPU (request-based billing) | $0.000024 / vCPU-s | 180,000 vCPU-s | `--max-instances 2` x `--cpu 2` | 2 x 2 vCPU x 30 d ≈ **$245/month** (≈ $8/day) |
| Cloud Run memory | $0.0000025 / GiB-s | 360,000 GiB-s | `--max-instances 2` x `--memory` | 1 GiB: ≈ $12/month; 2 GiB: ≈ $25/month |
| Cloud Run requests | $0.40 / million | 2 million | **nothing** but throughput | GET flood at ~1,000 req/s ≈ 2.6 B req ≈ **$1,000/month** (≈ $35/day) |
| Internet egress (.vpk downloads) | ≈ $0.12 / GiB (premium tier, NA) | 1 GiB (NA) | build throughput: 2 instances x 2 builds ÷ ~2–6 s | uncompressed 13.7 MB VPK at ~1 build/s ≈ 1.2 TB/day ≈ **$140/day**; gzip (2.9 MB) ≈ $30/day |
| Cloud Logging ingestion | $0.50 / GiB | 50 GiB | exclusions in setup-gcp.sh | without exclusions a GET flood writes ~1.3 KB/req (platform + app line) ≈ 110 GB/day ≈ $55/day; with them ≈ 10x less |
| Artifact Registry storage | $0.10 / GB-month | 0.5 GB | cleanup policy keeps 3 images | ~40 MB/image x 3 ≈ $0 |

Reading it:

- **`--max-instances` caps compute, not the bill.** Requests, egress and logs scale with
  *throughput*, and a cheap endpoint (`/healthz`, `/api/mesh`, `/api/defaults`, none rate-limited)
  can be hit thousands of times a second within two instances.
- **The per-IP rate limit is not a spend cap.** It stops one client, not a botnet or a host with a
  whole IPv6 /64 (if IPv6 reaches the service, every address is a new bucket).
- **The only hard stop is the budget kill switch** (section 3). Billing data lags by hours, so
  expect to pay for up to about a day of worst case (tens to low hundreds of dollars) before it trips.
  The budget emails at 50% tell you sooner.

## 2. Cloud Run flags (`deploy.sh`)

| Flag | Value | Why |
|---|---|---|
| `--service-account` | `catmod-run@<project>` with **no roles** | Without it Cloud Run uses the default compute SA, which has **Editor** on the project: a bug in an image decoder would become full project takeover (create VMs = crypto mining on your card). The API calls no Google API, image pulls use the Cloud Run service agent, and stdout logging needs no role. |
| `--max-instances` | 2 | Compute ceiling (above). Overridable with `MAX_INSTANCES`. |
| `--min-instances` | 0 | Scale to zero, free when idle. |
| `--concurrency` | 4 | 2 builds + 2 waiting in the app's queue (`QueueTimeout` 20 s). About 2 x `MAX_CONCURRENT_BUILDS`. |
| `--cpu` / `--memory` | 2 / 1Gi | See "Memory" below. |
| `--cpu-throttling` | (request-based billing) | CPU billed only while a request is in flight. Instance-based billing (`--no-cpu-throttling`) would bill idle time too. |
| `--cpu-boost` | on | Faster cold starts, billed only during startup. |
| `--timeout` | 120 s | Above the server's own `WriteTimeout` (90 s); a stuck request cannot bill longer than this. |
| `--ingress` | `all` | Browsers call the run.app URL directly. Use `internal-and-cloud-load-balancing` only with a load balancer in front (section 5), or the LB can be bypassed. |
| `--execution-environment` | gen1 | gVisor sandbox: smaller kernel attack surface; the static Go binary needs nothing gen2 offers. |
| `--allow-unauthenticated` | on | Public website API (accepted risk; the kill switch removes exactly this binding). |
| `--image` | `…/api@sha256:…` | Deploys the digest just pushed, not a mutable tag. `deploy.sh` also refuses a dirty tree (`ALLOW_DIRTY=1` to override) and `ALLOWED_ORIGINS=*`. |

Environment set by `deploy.sh`: `ALLOWED_ORIGINS`, `MAX_CONCURRENT_BUILDS=2`, `MAX_UPLOAD_MB=15`,
`RATE_LIMIT_RPM=60`, `BUILD_RATE_LIMIT_RPM=10`, `GOMEMLIMIT=800MiB`, `TRUSTED_PROXY_HOPS=1`.

### Memory

A build (or a texture preview) of up to six photos decodes each to full resolution (up to 60 MP).
If two run at once and the container goes over `--memory`, Cloud Run kills the instance, and with it
**every request in flight** on it. Measured locally on the main-branch API (`docker run --memory 1g
--cpus 2`, 6 x 60 MP PNGs of 180 KB each, sent to `/api/texture`):

| Config | 2 concurrent | 4 concurrent |
|---|---|---|
| 1Gi, no GOMEMLIMIT | — | **OOM-killed** (exit 137) |
| 1Gi, GOMEMLIMIT=800MiB | OK, peak 818 MiB | **OOM-killed** (peak 850 MiB, then killed) |
| 2Gi, GOMEMLIMIT=1700MiB | — | OK, peak 1.6 GiB |
| 1Gi, GOMEMLIMIT=800MiB, MAX_CONCURRENT_BUILDS=1 | — | OK, peak 822 MiB (requests queue: 3.7 / 7.4 / 11 / 15 s) |

`GOMEMLIMIT` is a *soft* limit: it makes the GC collect harder, but it cannot shrink a live heap
that is too big. The pipeline audit's decode-bomb fixes bring the worst allowed build to ~370 MB peak
heap (~6 s on 2 vCPU), so two at once fit under 800 MiB. That is why the default is
**1Gi + GOMEMLIMIT=800MiB + 2 builds**. It is safe only once those fixes are deployed.

| Option | How | Extra cost (worst case, 2 instances 24/7) | Trade-off |
|---|---|---|---|
| Default | `make deploy` | — | Relies on the ~370 MB/build bound from the pipeline fixes |
| More memory | `MEMORY=2Gi GOMEMLIMIT=1700MiB make deploy` | +≈ $13/month (memory is cheap next to CPU) | Most headroom; nothing changes for users |
| One build at a time | `MAX_CONCURRENT_BUILDS=1 make deploy` | none (less, if anything) | Halves build throughput per instance; queued users wait longer and hit the 20 s queue timeout sooner |

Keep `GOMEMLIMIT` about 15–20% under `--memory` (goroutine stacks, runtime, and non-heap memory sit
outside it).

### Client IP and `TRUSTED_PROXY_HOPS`

The per-IP rate limit reads the client IP from `X-Forwarded-For`. Anyone can send that header, so
only the entries appended by our own proxies can be trusted. Counting from the right:

- **Cloud Run direct (run.app URL): `TRUSTED_PROXY_HOPS=1`** (the default). Google's front end
  appends the real client IP as the last entry.
- **External Application Load Balancer (with or without Cloud Armor) in front: `TRUSTED_PROXY_HOPS=2`**.
  The LB appends `<client-ip>, <lb-ip>`. With 1, every user would share the LB's IP and one bucket,
  so the whole site would be rate-limited as one client.

Set it at deploy time: `TRUSTED_PROXY_HOPS=2 make deploy`. A value that is too high lets clients
spoof their IP with a forged header. A value that is too low puts everyone in one bucket.

## 3. Budget, alerts and the kill switch

**Budget** (`setup-gcp.sh` with `BILLING_ACCOUNT=...`; amount `BUDGET_USD`, default 5): emails the
billing admins at 50%, 90% and 100% of actual spend and at 100% of *forecast* spend, and publishes
every status update to the Pub/Sub topic `catmod-budget`. **A budget never stops spending by itself.**

By hand, if you skip the script:
```bash
gcloud billing budgets create --billing-account XXXXXX-XXXXXX-XXXXXX \
  --display-name catmod-<project> --budget-amount 5USD --filter-projects projects/<project> \
  --threshold-rule percent=0.5 --threshold-rule percent=0.9 --threshold-rule percent=1.0 \
  --threshold-rule percent=1.0,basis=forecasted-spend \
  --notifications-rule-pubsub-topic projects/<project>/topics/catmod-budget
```

**Kill switch** (`setup-killswitch.sh`, code in `backend/deploy/killswitch/`): a small Cloud Run
function subscribed to that topic. When cost ≥ `KILL_AT` x budget (default 1.0), it **removes the
`allUsers` invoker binding** from the service. Requests then get 403 from Google's front end, no
instance starts, and compute, egress and app logs stop. Nothing is deleted.

- Its service account holds a custom role with only `run.services.getIamPolicy` and
  `run.services.setIamPolicy`, bound on the one service. It cannot deploy code or touch anything else.
- Try it with `DRY_RUN=1` first, then publish a fake notification (the script prints the command).
- Undo it after you have looked at what happened:
  `gcloud run services add-iam-policy-binding catmod-api --region us-central1 --member allUsers --role roles/run.invoker`
- Logic tests: `make test-deploy` (stdlib `unittest`, no cloud access).
- **Nuclear option, not automated:** detaching billing from the project (`gcloud billing projects
  unlink <project>`) stops *everything*, but it can lead to resources being deleted after a grace
  period and breaks the registry. Do it by hand only if the kill switch is not enough.
- Why not "scale to 0"? Cloud Run has no "max-instances 0" for a public service. Removing the
  public binding has the same effect and can be undone in one command.

**Faster signal (optional):** budget data lags by hours. A Cloud Monitoring alert on
`run.googleapis.com/request_count` (for example > 50 req/s for 5 min) emails within minutes, and
`request_count` alerting is free.

## 4. Logging volume

The app writes one JSON line per request (never bodies or photos). Cloud Run *also* writes its own
request log line for every request. `setup-gcp.sh` adds three exclusions on the `_Default` sink
(excluded entries are not billed):

| Exclusion | Drops |
|---|---|
| `catmod-platform-ok` | Cloud Run's request log for status < 400 (the app line already covers these) |
| `catmod-4xx-sampled` | 99% of 4xx lines, platform and app (rate-limited bots, 404 scanners) |
| `catmod-get-ok-sampled` | 90% of successful GET lines from the app (`/healthz`, `/api/mesh`, `/api/defaults` floods) |

All 5xx lines, panics, errors and POST successes are kept. Platform 429 and 503 lines (Cloud Run
saying "max instances reached") are 4xx/5xx, so they are kept or sampled. Retention stays at the free
30 days.

## 5. Edge protection: worth it?

| Option | What it adds | Fixed cost | Variable cost | Verdict |
|---|---|---|---|---|
| Nothing extra (today) | App per-IP rate limits, max-instances, budget + kill switch | $0 | — | **Recommended at this scale.** |
| External Application LB + serverless NEG | Custom domain, Cloud CDN for `/api/mesh` and `/api/defaults` | ≈ $18/month (forwarding rule) | ≈ $0.008/GB processed | Only if you need a custom domain or CDN |
| + Cloud Armor Standard | Edge rate limiting per IP (`rate_based_ban`), geo/IP deny lists, preconfigured WAF rules | +$5/policy + $1/rule per month | +$0.75 / million requests | Blocks floods before they bill Cloud Run requests, but still costs $0.75/M itself. Worth it only if attacked repeatedly |
| Cloud Armor Enterprise | Adaptive Protection (L7 DDoS ML), DDoS bill protection | hundreds of $/month (PAYG) or ≈ $3,000/month (annual) | — | Far beyond this project's budget |
| API Gateway | API keys, per-key quotas | $0 | $3 / million calls after 2 M | Keys would ship in a public static site, so anyone can read them; it adds a hop and cost for little protection. Not recommended |

If you add an LB: deploy with `--ingress internal-and-cloud-load-balancing` (otherwise the run.app
URL bypasses Cloud Armor) and `TRUSTED_PROXY_HOPS=2`.

## 6. Container image

- Two stages: `golang` (build) → `gcr.io/distroless/static-debian13:nonroot` (run). The final image
  has no shell, no package manager, no compiler and no source: only `/app/server` (static) and
  `/app/templates/`. 38.9 MB.
- **Base images pinned by digest.** Update by bumping the tag and resolving the new digest (command
  in the Dockerfile header). Dependabot or Renovate (`package-ecosystem: docker`, directory
  `/backend`) can open those PRs.
- Runs as UID/GID **65532** (numeric, so a runtime can verify it is not root). Files are root-owned,
  so the process cannot rewrite its binary or the game files.
- `.dockerignore` is an allow-list (`backend/`, `templates/`). It also excludes `.env*`, `*.pem`,
  `*.key`, credential JSON, `.git` and `backend/deploy/`.
- `make docker-run` mirrors production locally: `--read-only --cap-drop ALL
  --security-opt no-new-privileges`, bound to 127.0.0.1 only.
- The image contains Valve's files: the Artifact Registry repo **must stay private**. `setup-gcp.sh`
  fails if it finds `allUsers` / `allAuthenticatedUsers` on the repo.
- Registry cost: the cleanup policy keeps the 3 newest versions and deletes the rest after 1 day.

## 7. CI (GitHub Actions)

- `permissions: contents: read`: the `GITHUB_TOKEN` cannot push, comment or release.
- Every action is pinned to a **full commit SHA** (version in a comment). A compromised or moved
  tag cannot inject code. Bump them with Dependabot (`package-ecosystem: github-actions`) or Renovate.
- `persist-credentials: false` on checkout: the token is not left in `.git/config` for later steps
  (or a malicious dependency's install script) to read.
- Triggers are `push` and `pull_request` only, **never `pull_request_target`**. Fork PRs run with a
  read-only token and no secrets, and no workflow uses secrets at all.
- `concurrency` cancels superseded runs, and `timeout-minutes: 15` stops a hung job from burning
  minutes.
- **No CD.** Deploys run from a developer machine (`make deploy`). If you automate them, use
  **Workload Identity Federation** (`google-github-actions/auth` with `workload_identity_provider`,
  `id-token: write` on that job only, and an attribute condition restricting
  `assertion.repository` and `assertion.ref == 'refs/heads/main'`), **never** a JSON key in a
  secret. Give the deployer SA only `roles/run.developer` on the service,
  `roles/artifactregistry.writer` on the repo, and `roles/iam.serviceAccountUser` on `catmod-run`.
  Run deploys on `push` to `main` with a protected `environment`, never on PRs.

## 8. Secrets

There are none today: the API holds no credentials and calls no Google API. If one is ever needed,
store it in Secret Manager, mount it with `--set-secrets`, and grant
`roles/secretmanager.secretAccessor` on **that one secret** to `catmod-run`. Never put it in
`--set-env-vars` (readable by anyone with `run.services.get`) or in the image.

## 9. Recommended outside this deploy scope (owned by the API code)

- Rate-limit buckets should key IPv6 clients by /64, not by full address.
- `/api/build`: send gzip regardless of `Accept-Encoding` (browsers always accept it), or reject
  clients that do not accept it. That cuts worst-case egress ~5x (13.7 MB → 2.9 MB).
- `/api/mesh?shape=medallions&cap_deg=…` computes geometry per request with no rate limit and no
  build-slot gate. Cache it per rounded `cap_deg`, or put it under a (generous) GET rate limit.
