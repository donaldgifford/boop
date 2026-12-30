# boopd config (ADR-0004, DESIGN-0001 § API / Interface Changes).
# docs/config.md describes every setting, its default and its chart key.
# The chart renders this file from its values; `boopd config validate`
# checks it without starting anything.

# Where the chart mounts the Secrets named below: <dir>/<name>/<key>.
secrets_dir = "/etc/boopd/secrets"

renovate {
  # Renovate keeps the tag and digest current.
  image         = "ghcr.io/renovatebot/renovate:44-full@sha256:0f5b1a9e4c3d2b1a0f9e8d7c6b5a4938271605f4e3d2c1b0a9f8e7d6c5b4a392"
  # config_paths lists the files a repository is onboarded by, in
  # precedence order. Omitted, it is Renovate's own GitHub list, so boopd
  # parses the file Renovate reads: renovate.json{,c,5},
  # .github/renovate.json{,c,5}, .renovaterc, .renovaterc.json{,c,5}.
  # Each path is one GraphQL lookup per repository during discovery:
  # config_paths = ["renovate.json5"] (what repo-guardian writes) probes
  # 100 repositories per query instead of 10 (INV-0002).
  shared_preset = "github>boop-bot/renovate-config:default.json"
  log_level     = "info"
  dry_run       = "full" # spike comparison runs

  # Merged into RENOVATE_CONFIG; an explicit false is preserved.
  global {
    prHourlyLimit = 0
  }

  redis_secret_ref {
    name = "boopd-redis"
    key  = "url"
  }
  # Or, for a Secret holding only the password:
  #   redis_url = "redis://renovate@boopd-redis:6379"
  #   redis_password_secret_ref {
  #     name = "boopd-redis-password"
  #     key  = "password"
  #   }
}

runs {
  namespace       = "boopd" # where Jobs are created; the worker's own namespace
  pending_timeout = "10m"
  max_concurrent  = 20 # cluster-capacity cap across installations (OQ12)
}

profile "baseline" {
  pod {
    labels = { "boopd.dev/egress" = "baseline" } # selects a NetworkPolicy, if the chart renders them
    resources {
      requests = { cpu = "1", memory = "2Gi" }
      limits   = { cpu = "2", memory = "4Gi" }
    }
  }
}

profile "node" {
  inherit = "baseline" # scripts are already ignored by default
}

# Sandboxed profiles run in the sandbox block's runtime class
# (DESIGN-0005): their builds execute repository code. The sandbox owns
# placement, so their pods set no runtime_class_name, node_selector or
# toleration.
profile "jvm" {
  inherit           = "baseline"
  sandboxed         = true
  unsafe_executions = ["gradleWrapper"] # Renovate's allowedUnsafeExecutions, sandbox only
  egress_allow      = ["repo1.maven.org", "services.gradle.org", "plugins.gradle.org"]
}

profile "python" {
  inherit      = "baseline"
  sandboxed    = true
  egress_allow = ["pypi.org", "files.pythonhosted.org"]
  pod {
    labels = { "boopd.dev/egress" = "python" }
    resources {
      limits = { memory = "6Gi" }
    }
  }
  # No PIP_ONLY_BINARY or UV_NO_BUILD: they do not stop a git+ or
  # direct-reference build, and pip-compile writes the flag into the lock
  # file (IMPL-0006 OQ12). The sandbox contains repository code.
}

profile "strict" {
  inherit = "python" # the posture for an ecosystem not yet classified
}

order           = ["baseline", "node", "jvm", "python", "strict"] # ascending strictness
default_profile = "baseline"
unknown_profile = "strict"

# Every matching rule contributes; the strictest wins.
profile_rule {
  extends  = ["github>boop-bot/renovate-config:python"]
  managers = ["pip_requirements", "pip_setup", "pipenv", "poetry", "pep621", "pip-compile", "pyenv"]
  profile  = "python"
}

profile_rule {
  extends  = ["github>boop-bot/renovate-config:jvm"]
  managers = ["gradle", "gradle-wrapper", "maven", "maven-wrapper"]
  profile  = "jvm"
}

profile_rule {
  extends  = ["github>boop-bot/renovate-config:node"]
  managers = ["npm", "bun"]
  profile  = "node"
}

# The sandboxed tier (DESIGN-0005). Without it, sandboxed profiles and
# repositories with a floor manager fail closed with NeedsSandbox; with
# it, they run under the RuntimeClass with the narrowed token and egress.
# sandbox {
#   runtime_class   = "kata"          # placement comes from the RuntimeClass
#   service_account = "boopd-sandbox" # no RBAC; the chart creates it
#
#   # Optional: dedicated nodes for sandboxed Jobs only.
#   # node_selector = { "boopd.dev/sandbox" = "true" }
#   # toleration {
#   #   key    = "boopd.dev/sandbox"
#   #   value  = "true"
#   #   effect = "NoSchedule"
#   # }
#
#   egress_allow = [
#     "github.com", "api.github.com", "codeload.github.com",
#     "objects.githubusercontent.com", "release-assets.githubusercontent.com",
#     "ghcr.io",
#   ]
#   floor_mode      = "report" # "enforce" sandboxes floor managers and forces them off elsewhere
#   floor_add       = []       # managers to sandbox in addition to the built-in floor
#   pending_timeout = "11m"    # VM boot included; runs.pending_timeout + 60s by default
# }

# Webhook ingest (DESIGN-0003): `boopd ingest` serves GitHub's deliveries
# for every app with a webhook block. Omit the block for the defaults.
ingest {
  path         = "/webhooks/github" # the only path the Ingress or HTTPRoute exposes
  settle       = "30s"              # gather a burst of events into one run
  min_interval = "5m"               # least time between run starts; checkbox clicks skip it
  audit_every  = "15m"              # delivery audit Schedule, per app with a webhook
}

app "boop-bot" {
  endpoint      = "https://api.github.com"
  app_id        = 123456
  installations = [] # optional allowlist; empty means every installation
  cadence       = "24h"
  # While a run reports an update held by a Renovate schedule, the
  # repository runs this often instead, so the schedule's window is met.
  schedule_cadence = "2h"

  private_key_secret_ref {
    name = "boop-bot-app"
    key  = "private-key.pem"
  }

  discovery {
    every         = "6h" # Schedule interval; also the RepoWorkflow absence base
    probe         = "graphql"
    skip_forks    = true
    skip_archived = true
  }

  # Limits are discovered, never configured.
  budget {
    reserve_fraction    = 0.10
    max_concurrent_runs = 10 # per-installation cap for secondary limits; 0 = budget only
    default_estimate    = { core = 300, graphql = 150 }
  }

  # Deliveries from this App reach ingest. Events boop-bot itself sends
  # are recorded but never routed.
  webhook {
    bot = "boop-bot[bot]" # default: "<app label>[bot]"
    secret_ref {
      name = "boop-bot-webhook"
      key  = "secret"
    }
  }
}

# The product store (DESIGN-0004), off by default; on here for the
# security blocks below. artifacts is the object store boopd-scan writes
# SBOMs and scanner output to (DESIGN-0006); the client settings below
# are the ones Garage needs.
store {
  enabled = true

  owner_dsn_secret_ref { # migrate, rebuild
    name = "boopd-store"
    key  = "owner-dsn"
  }
  dsn_secret_ref { # worker
    name = "boopd-store"
    key  = "worker-dsn"
  }
  ingest_dsn_secret_ref { # ingest
    name = "boopd-store"
    key  = "ingest-dsn"
  }
  ro_dsn_secret_ref { # api
    name = "boopd-store"
    key  = "ro-dsn"
  }
  scan_dsn_secret_ref { # boopd-scan
    name = "boopd-store"
    key  = "scan-dsn"
  }

  artifacts {
    endpoint = "https://garage.example.internal"
    bucket   = "boopd-artifacts"
    region   = "garage"
    credentials_secret_ref {
      name = "boopd-artifacts"
    }
    path_style        = true
    request_checksum  = "when_required"
    response_checksum = "when_required"
  }

  retention {
    findings_resolved = "9600h" # 400 days
    scans             = "9600h" # 400 days
    sbom_objects      = "2160h" # 90 days
    scan_objects      = "2160h" # 90 days
  }
}

# Security data and boopd-scan (ADR-0010), off by default. The runner
# images are the pins the parsers' golden files were recorded from
# (internal/scan/testdata): bump one and re-record together, or
# TestRunnerPins fails.
security {
  enabled = true

  # Which findings each proposed update fixes (DESIGN-0009), and what
  # the pull request says about it: Renovate package rules in the run's
  # global config. Private repositories get labels and a note naming the
  # advisories, public ones a single label.
  effects {
    enabled   = true
    max_rules = 100
  }

  annotate {
    private = "full"
    public  = "labels"
    label   = "security"
  }

  # What each image update fixes inside the image (DESIGN-0012): both
  # sides resolved to a platform digest, scanned once for the fleet, and
  # matched. boopd-scan fetches only from the allowed hosts; Docker Hub
  # needs a credential or a mirror, as anonymous pulls run out. A
  # registry at a private address (LAN or in-cluster) needs its own
  # block with private = true, and an egress rule in the chart.
  images {
    enabled        = true
    platforms      = ["linux/amd64"]
    max_image_size = "4Gi"
    max_concurrent = 2
    tag_ttl        = "24h"
    retention      = "720h"

    allow = [
      "docker.io", "ghcr.io", "quay.io", "gcr.io",
      "registry.k8s.io", "mcr.microsoft.com", "public.ecr.aws",
    ]

    registry "docker.io" {
      credentials_secret_ref {
        name = "boopd-image-pull"
        key  = "docker.io"
      }
    }
  }
}

# Security policy (DESIGN-0010): which proposed updates become pull
# requests. Every repository is prioritized by tier; the two named here
# are gated to five open pull requests, one kept for routine updates.
security_policy "default" {
  mode            = "prioritize"
  renovate_alerts = "keep"
}

security_policy "gated" {
  mode              = "gate"
  slots             = 5
  reserved_routine  = 1
  overflow          = 2
  min_tier          = "high"
  epss_promote      = 0.5
  introduces_demote = true
  renovate_alerts   = "disable"

  max_findings_age = "168h"
  max_db_age       = "72h"
}

policy_rule {
  owners = ["donaldgifford"]
  repos  = ["donaldgifford/boop", "donaldgifford/repo-guardian"]
  policy = "gated"
}

default_security_policy = "default"

# Update assessment (DESIGN-0011): each pull request's signals and
# outcome, computed by boopd-scan from the store. Needs security and
# boopd-scan.
assessment {
  enabled = true

  # The classifier (IMPL-0007 Phase 17) reads each open pull request's
  # release notes with a model; its answer is shown, never acted on.
  # With use_public, use_private and shadow empty, as here, no
  # classifier runs. The classifier blocks below are commented examples
  # with placeholder hosts: uncomment one with real endpoints, then name
  # it here, e.g.
  #
  #   use_public  = "jev"     # shown for public packages
  #   use_private = "local"   # shown for the rest; local endpoints only
  #   shadow      = ["haiku"] # run and stored, not shown
  use_public        = ""
  use_private       = ""
  shadow            = []
  public_registries = ["npm", "pypi", "golang", "cargo", "gem", "maven", "nuget"]
  max_per_day       = 500
  max_input_bytes   = 16384

  # Jev, through TypeSafe's System One API (DESIGN-0011 § A System One
  # classifier). url defaults to https://api.typesafe.ai; pin the model.
  # classifier "jev" {
  #   provider          = "systemone"
  #   model             = "jev-1.14.0"
  #   max_spend_per_day = 1.00 # US dollars a UTC day; Jev's price is the default
  #
  #   api_key_secret_ref {
  #     name = "boopd-classifiers"
  #     key  = "typesafe"
  #   }
  # }

  # An OpenAI-compatible model, tried in `use` order: in the cluster
  # first, then hosted.
  # classifier "local" {
  #   provider = "openai-compatible"
  #   model    = "small-local-model"
  #   use      = ["in-cluster", "hosted"]
  #
  #   endpoint "in-cluster" {
  #     url   = "http://classifier.models.svc.cluster.local:8080/v1"
  #     local = true
  #   }
  #
  #   endpoint "hosted" {
  #     url   = "https://classifier.example/v1"
  #     model = "small-hosted-model"
  #
  #     api_key_secret_ref {
  #       name = "boopd-classifiers"
  #       key  = "local"
  #     }
  #   }
  # }

  # Anthropic's API.
  # classifier "haiku" {
  #   provider = "anthropic"
  #   model    = "claude-haiku-5-5"
  #   # url defaults to https://api.anthropic.com; local defaults to false.
  #
  #   api_key_secret_ref {
  #     name = "boopd-classifiers"
  #     key  = "anthropic"
  #   }
  # }

  # Record every classifier call in Langfuse (DESIGN-0014 § Pipeline 2).
  # LANGFUSE_BASE_URL, LANGFUSE_PUBLIC_KEY, LANGFUSE_SECRET_KEY and the
  # BOOPD_LANGFUSE_* variables override these.
  # langfuse {
  #   enabled         = true
  #   url             = "https://langfuse.example.com"
  #   project_id      = "cm4example"
  #   public_key      = "pk-lf-example"
  #   capture_content = true
  #
  #   secret_key_secret_ref {
  #     name = "boopd-langfuse"
  #     key  = "secret-key"
  #   }
  # }
}

app "boop-scan" {
  role   = "scan"
  app_id = 654321

  private_key_secret_ref {
    name = "boop-scan-app"
    key  = "private-key.pem"
  }
}

scans {
  namespace = "boopd"
}

runner "syft" {
  image  = "ghcr.io/anchore/syft:v1.57.2@sha256:e97e20b6e6d1699c60296b66ab337941724f9bd06ac279d893eda89601fc4b2a"
  format = "cyclonedx-json"
}

runner "trivy" {
  # boop-trivy (images/boop-trivy) is this Trivy with its checks bundle.
  image    = "ghcr.io/aquasecurity/trivy:0.77.0@sha256:6c905f47039ccead7e05e9c452b9a880e02d5a410d7eb6b70fa71fd9f7f54a36"
  scanners = ["misconfig", "secret", "license"]
}

runner "grype" {
  image = "ghcr.io/anchore/grype:v0.122.1@sha256:661583704a253c0448ed63998b5ea2cd9d5a76ee71eedc4aed439b8ce3e93a1c"

  db {
    check_every = "1h"
    max_age     = "48h"
    volume_size = "15Gi"
  }
}

# Import sources (DESIGN-0008): findings and SBOMs from outside boopd,
# under the source's name. osv pulls advisories for the stored
# components; ci-grype is pushed by a pipeline (boopd-scan import).
source "osv" {
  adapter = "osv"
  mode    = "pull"
  every   = "6h"
}

source "ci-grype" {
  adapter     = "cyclonedx"
  mode        = "push"
  stale_after = "336h"
}

# OpenTelemetry tracing from every process (DESIGN-0014 § Pipeline 1).
# The OTEL_* environment variables override these; OTEL_SDK_DISABLED=true
# turns tracing off.
# telemetry {
#   tracing {
#     enabled             = true
#     endpoint            = "http://alloy-external.alloy.svc.cluster.local:4318"
#     sampler_arg         = 0.1
#     resource_attributes = { "deployment.environment" = "prod" }
#   }
# }
