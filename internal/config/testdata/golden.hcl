# Golden config: the design's example with the values the jobspec tests'
# baseInput uses, so the rendered BuildInput can be compared field by field.

# Where the chart mounts the Secrets named below: <dir>/<name>/<key>.
secrets_dir = "/etc/boopd/secrets"

renovate {
  # Renovate keeps the tag and digest current.
  image         = "ghcr.io/renovatebot/renovate:44-full@sha256:0000000000000000000000000000000000000000000000000000000000000000"
  # config_paths lists the files a repository is onboarded by, in
  # precedence order. Omitted, it is Renovate's own GitHub list, so boopd
  # parses the file Renovate reads: renovate.json{,c,5},
  # .github/renovate.json{,c,5}, .renovaterc, .renovaterc.json{,c,5}.
  shared_preset = "github>boop-bot/renovate-config:default.json"
  log_level     = "info"
  git_author    = "boop-bot <boop-bot[bot]@users.noreply.github.com>"

  # Merged into RENOVATE_CONFIG; an explicit false is preserved.
  global {
    prHourlyLimit = 2
    automerge     = false # an explicit false survives
  }

  redis_secret_ref {
    name = "boopd-redis"
    key  = "url"
  }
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

profile "python" {
  inherit = "baseline"
  pod {
    runtime_class_name = "gvisor" # omit if the cluster has no sandboxing runtime
    labels             = { "boopd.dev/egress" = "python" }
    resources {
      limits = { memory = "6Gi" }
    }
  }
  renovate {
    # Passed to child processes by Renovate.
    customEnvVariables = {
      PIP_ONLY_BINARY = ":all:" # pip, pip-compile, pipenv: never build an sdist
      UV_NO_BUILD     = "1"     # uv: never build an sdist
    }
  }
}

profile "jvm" {
  inherit           = "baseline"
  sandboxed         = true
  unsafe_executions = ["gradleWrapper"]
  egress_allow      = ["repo1.maven.org", "services.gradle.org"]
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
  extends  = ["github>boop-bot/renovate-config:node"]
  managers = ["npm", "bun"]
  profile  = "node"
}

sandbox {
  runtime_class = "kata"
  node_selector = { "boopd.dev/sandbox" = "true" }
  toleration {
    key    = "boopd.dev/sandbox"
    value  = "true"
    effect = "NoSchedule"
  }
  egress_allow = ["github.com", "api.github.com"]
  floor_add    = ["gomod"]
}

app "boop-bot" {
  endpoint      = "https://api.github.com"
  app_id        = 123456
  installations = [] # optional allowlist; empty means every installation
  cadence       = "24h"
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
}
