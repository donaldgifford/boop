# Scanner output fixtures

Real output of the three pinned scanner images (IMPL-0007 task 1.12),
for the parser golden tests of phases 6 to 8 and the stub scanner image
(`test/stub-scanner`).

## Trees

`trees.txtar` holds four small fixture repositories, kept in one
archive so this repository's own dependency tooling never reads their
manifests. Every pinned version is old on purpose.

| Tree | Contents | Recorded |
| - | - | - |
| `go` | `go.mod` with gin 1.6.0 and x/text 0.3.5 | 3 components, 7 Grype matches |
| `node` | `package.json`, lockfile v3 with lodash 4.17.15 and minimist 1.2.0, MIT `LICENSE` | 4 components, 7 matches, 2 Trivy licences |
| `python` | `requirements.txt` with requests 2.19.0, Django 3.2.0, PyYAML 5.3 | 4 components, 47 matches |
| `terraform` | a public S3 bucket ACL, SSH open to the world, a Dockerfile on Alpine 3.12 | no components, 14 Trivy misconfigurations |
| `secret` | `prod.env` with a planted fake GitHub token, written by `record.sh` (not kept in the archive) | Trivy only: 1 secret, redacted |
| `mixed` | lockfile v3 with minimist 1.2.5, one Terraform rule with SSH open to the world, and the `secret` tree's `prod.env` (written by `record.sh`) | 2 components, 1 Grype match, 1 Trivy misconfiguration, 1 secret: the scan e2e's one finding of each kind (IMPL-0007 21.1) |

## Recording

Recorded on 2026-12-05 (`mixed` on 2026-12-06, against that day's
Grype database) with `./record.sh`, which unpacks the trees and
runs, for each:

```sh
syft scan dir:/src -o cyclonedx-json            > syft/<tree>.cdx.json
grype sbom:/in/<tree>.cdx.json -o json          > grype/<tree>.json
trivy fs --quiet --scanners misconfig,secret,license \
  --format json /src                            > trivy/<tree>.json
```

`grype/db-status.json` is `grype db status -o json` for the database
the matches used, recorded by `record.sh` after the loop.

`grype/db-status-old.json` is the same command from grype v0.122.1 on
2026-12-30 over a database built on 2026-12-06, with the update Job's
environment (age validation on). Grype calls a database older than five
days invalid: it logs the error, exits 1, and still prints the status
with `built`, `"valid": false` and an `error` (IMPL-0010 6.3). Recorded
by hand from the local `boop-grype-db` volume, mounted read-only:

```sh
docker run --rm --entrypoint /grype -v boop-grype-db:/cache:ro \
  -e GRYPE_DB_CACHE_DIR=/cache -e GRYPE_CHECK_FOR_APP_UPDATE=false \
  ghcr.io/anchore/grype:v0.122.1 db status -o json
```

The images, pinned in `record.sh`:

- `ghcr.io/anchore/syft:v1.57.2`
- `ghcr.io/anchore/grype:v0.122.1`
- `ghcr.io/aquasecurity/trivy:0.77.0`

Grype matches against its database of the day, so a re-recording
changes `grype/*.json` even with the same image. Bump a pin and
re-record together; the golden tests pin each parser to this output.
The trees are mounted at `/src`, so no host path appears in the
output.
