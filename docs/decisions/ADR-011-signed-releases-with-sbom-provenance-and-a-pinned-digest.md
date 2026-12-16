# ADR-011: Signed releases with SBOM, provenance and a pinned image digest

## Status

Accepted

## Date

2026-12-11

## Context

The portal is installed from an image and a Helm chart that others pull from a registry and run
with rights over virtual keys. The design's quality bar is the owner's requirement "no
vulnerabilities, no races"; for the image it asks for a multi-stage, static, distroless nonroot
build with a read-only root file system, an SBOM, SLSA provenance and cosign keyless signing on
every release, the Helm chart as a signed OCI artefact, and releases cut by hand from `main` by a
workflow that creates the tag ([design.md](../design.md#quality-bar)).

Issue [#5](https://github.com/mahauber/agentgateway-portal/issues/5) (2026-12-11) adopted the
practices of gruntwork-io/terragrunt that fit this project, among them "a manual release that
publishes a signed multi-arch image and Helm chart to GHCR with SBOM, provenance and signed
checksums"; pull request #3 built `release.yml`. Release 0.1.0 was published and verified on
2026-12-11 ([#36](https://github.com/mahauber/agentgateway-portal/issues/36)).

[#55](https://github.com/mahauber/agentgateway-portal/issues/55) found one gap: the chart's
default image was a tag, so what it pulled depended on the registry at install time. It was
closed by pull request #58 on 2026-12-12.

## Decision

`release.yml` runs by hand on `main` with a `version` and four jobs in a row; the steps are in
AGENTS.md ("CI and releases"):

- **`draft`** checks the version against `CHANGELOG.md` and creates the draft release with that
  section's notes.
- **`image`** builds `linux/amd64` and `linux/arm64`, pushes the index by digest without a tag,
  and **fails on a fixed HIGH or CRITICAL Trivy finding** in that digest. Only then it tags the
  digest, **signs** the index and its platform images with cosign (keyless), attests an **SPDX
  SBOM** per platform (syft) and the **build provenance** (`actions/attest-build-provenance`).
- **`chart`** starts after the image. In a copy of the chart it sets `image.digest` and the
  `artifacthub.io/images` annotation to the release's index digest, packages it with the release's
  version, checks that the values, the annotation and the rendered Deployment name exactly that
  image, pushes it to `oci://ghcr.io/mahauber/charts` and **signs** it. **No digest is ever
  committed to `main`.**
- **`publish`** attaches the chart, the SBOMs and the digest files, writes **`SHA256SUMS`**, signs
  it with cosign into a Sigstore bundle, and publishes the release, which creates the tag.

Permissions are set per job; only the jobs that sign get `id-token: write`, and no release job
restores an Actions cache. [SECURITY.md](../../SECURITY.md) says how to verify the image, its
signatures and attestations, the chart and the checksums.

## Alternatives considered

### An image tag as the chart's default

- The state of 0.1.0: `image.digest` was empty and the chart pulled `repository:tag`.
- Rejected in #55: what an installation runs then depends on the registry at install time, not on
  the release.

No other alternatives are recorded.

## Consequences

- A release stops when a fixed HIGH or CRITICAL finding is in the image, apart from those in
  `.trivyignore.yaml`. Findings without a fix do not stop it; the weekly scan reports new findings
  in the image and the tree.
- A chart from 0.2.0 on runs the image it was released with. An installation that sets only
  `image.tag` to another version still runs the release's digest, since the digest wins; it sets
  `image.digest` to that image's digest or to `""` (pull request #58, `CHANGELOG.md`).
- The chart waits for the image, so a release takes a few minutes longer.
- Verifying is the installer's step, with cosign and the GitHub CLI as `SECURITY.md` shows.
- GitHub creates the packages as private on the first release; making them public was a manual step
  on each package's settings page (AGENTS.md, "CI and releases").
