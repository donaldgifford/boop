-- Findings, SBOMs and scans (DESIGN-0006 § Records, § Data Model). Like
-- every projection they are kept by the applies and rebuilt from
-- events, so there are no foreign keys. Package identity is the purl in
-- canonical form, its base (type, namespace and name) and its version;
-- distro is part of identity for deb, rpm and apk only.

-- +goose Up
UPDATE store_meta SET schema_version = 8;

-- One row per scanner execution or import.
CREATE TABLE scans (
    id             text PRIMARY KEY,
    repo_id        bigint,
    source         text        NOT NULL,
    source_version text        NOT NULL DEFAULT '',
    commit_sha     text        NOT NULL DEFAULT '',
    -- The vulnerability database build, when there is one.
    db_version     text        NOT NULL DEFAULT '',
    outcome        text        NOT NULL DEFAULT '',
    started_at     timestamptz NOT NULL,
    finished_at    timestamptz,
    cause_key      text,
    updated_at     timestamptz NOT NULL
);

CREATE INDEX scans_repo_started_idx ON scans (repo_id, started_at DESC);
CREATE INDEX scans_started_idx ON scans (started_at);

-- The current SBOM per repository and source; older ones are history
-- in events and objects.
CREATE TABLE sboms (
    repo_id         bigint      NOT NULL,
    source          text        NOT NULL,
    commit_sha      text        NOT NULL DEFAULT '',
    format          text        NOT NULL,
    object_key      text        NOT NULL,
    sha256          text        NOT NULL,
    component_count integer     NOT NULL DEFAULT 0,
    generated_at    timestamptz NOT NULL,
    PRIMARY KEY (repo_id, source)
);

-- The current component set of a repository, replaced per SBOM.
CREATE TABLE components (
    repo_id   bigint NOT NULL,
    source    text   NOT NULL,
    purl      text   NOT NULL,
    purl_base text   NOT NULL,
    version   text   NOT NULL DEFAULT '',
    distro    text   NOT NULL DEFAULT '',
    scope     text   NOT NULL DEFAULT 'unknown',
    locations text[] NOT NULL DEFAULT '{}',
    PRIMARY KEY (repo_id, source, purl)
);

CREATE INDEX components_purl_idx ON components (purl_base, version);
CREATE INDEX components_repo_idx ON components (repo_id);

-- One row per vulnerability, under its canonical identifier: CVE, then
-- GHSA, then the source's own. Every other name is an alias.
CREATE TABLE advisories (
    id           text PRIMARY KEY,
    aliases      text[]      NOT NULL DEFAULT '{}',
    summary      text        NOT NULL DEFAULT '',
    -- The highest any source has reported.
    severity     text        NOT NULL DEFAULT 'unknown',
    cvss         double precision,
    cvss_vector  text        NOT NULL DEFAULT '',
    epss         double precision,
    kev          boolean     NOT NULL DEFAULT false,
    published_at timestamptz,
    modified_at  timestamptz,
    urls         text[]      NOT NULL DEFAULT '{}',
    range_text   text        NOT NULL DEFAULT '',
    -- Guard: the newest advisory.updated applied, for the fields the
    -- newest source wins (summary, EPSS, KEV, dates).
    updated_at   timestamptz NOT NULL
);

CREATE INDEX advisories_aliases_idx ON advisories USING gin (aliases);

-- One row per issue per repository per source. repo_id is null for an
-- external finding tied to no repository.
CREATE TABLE findings (
    id             bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    fingerprint    text        NOT NULL,
    repo_id        bigint,
    source         text        NOT NULL,
    kind           text        NOT NULL,
    advisory_id    text,
    rule_id        text,
    purl           text,
    purl_base      text,
    version        text,
    distro         text,
    fixed_versions text[]      NOT NULL DEFAULT '{}',
    fix_state      text        NOT NULL DEFAULT 'unknown',
    severity       text        NOT NULL DEFAULT 'unknown',
    location       jsonb       NOT NULL DEFAULT '{}'::jsonb,
    title          text        NOT NULL DEFAULT '',
    state          text        NOT NULL DEFAULT 'open',
    first_seen_at  timestamptz NOT NULL,
    last_seen_at   timestamptz NOT NULL,
    resolved_at    timestamptz,
    scan_id        text
);

CREATE UNIQUE INDEX findings_identity_idx ON findings (repo_id, source, fingerprint) NULLS NOT DISTINCT;
CREATE INDEX findings_repo_state_idx ON findings (repo_id, state, severity);
CREATE INDEX findings_advisory_idx ON findings (advisory_id);
CREATE INDEX findings_purl_idx ON findings (purl_base, version);

-- The order guard of findings.synced: the newest set applied per
-- repository (0 for none) and source. An older set is ignored, so a
-- late delivery never reopens what a newer one resolved.
CREATE TABLE finding_sets (
    repo_id     bigint      NOT NULL,
    source      text        NOT NULL,
    observed_at timestamptz NOT NULL,
    scan_id     text        NOT NULL DEFAULT '',
    PRIMARY KEY (repo_id, source)
);

-- +goose Down
UPDATE store_meta SET schema_version = 7;
DROP TABLE finding_sets, findings, advisories, components, sboms, scans;
