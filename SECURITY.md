# Security policy

## Reporting a vulnerability

Report vulnerabilities privately through GitHub's private vulnerability reporting: open
[Report a vulnerability](https://github.com/mahauber/agentgateway-portal/security/advisories/new)
on the repository's Security tab. Do not open a public issue, pull request or discussion for a
vulnerability.

Include what is affected (version or commit), how to reproduce it, and the impact you see. A fix
is published together with a GitHub security advisory, which credits the reporter unless they ask
not to be named.

## Supported versions

Only the newest release receives fixes.

## Verifying a release

The workflow `.github/workflows/release.yml`, run on `main`, builds every release `v<version>` and
signs it keyless with Sigstore. The signing certificate names that workflow as the identity and
GitHub Actions as the issuer, so a signature that verifies against both came from that workflow in
this repository. Images and charts carry the version without the `v`.

```bash
VERSION=0.1.0
IDENTITY=https://github.com/mahauber/agentgateway-portal/.github/workflows/release.yml@refs/heads/main
ISSUER=https://token.actions.githubusercontent.com
```

### Image

The image `ghcr.io/mahauber/agentgateway-portal` is a multi-arch index (linux/amd64, linux/arm64).
Its digest is in the release asset `image-digest.txt`; deploy by that digest.

```bash
IMAGE=$(cat image-digest.txt)
cosign verify --certificate-identity "$IDENTITY" --certificate-oidc-issuer "$ISSUER" "$IMAGE"
gh attestation verify "oci://$IMAGE" --repo mahauber/agentgateway-portal
```

The second command checks the SLSA build provenance. Each platform image carries its SPDX SBOM as
a signed attestation, also attached to the release as `sbom-linux-<arch>.spdx.json`:

```bash
PLATFORM=$(docker buildx imagetools inspect --raw "$IMAGE" |
  jq -r '.manifests[] | select(.platform.architecture == "amd64") | .digest')
cosign verify-attestation --type spdxjson --certificate-identity "$IDENTITY" \
  --certificate-oidc-issuer "$ISSUER" "ghcr.io/mahauber/agentgateway-portal@$PLATFORM"
```

### Helm chart

The chart is the OCI artefact `oci://ghcr.io/mahauber/charts/agentgateway-portal`; its digest is in
the release asset `chart-digest.txt`.

```bash
CHART=$(cat chart-digest.txt)
cosign verify --certificate-identity "$IDENTITY" --certificate-oidc-issuer "$ISSUER" "$CHART"
helm pull oci://ghcr.io/mahauber/charts/agentgateway-portal --version "$VERSION"
```

From the release after 0.1.0 on, the chart's default image is the image of the same release: the
release workflow sets `image.digest` in the packaged chart's values to the digest in
`image-digest.txt` and names `ghcr.io/mahauber/agentgateway-portal:<version>@<digest>` in its
annotation `artifacthub.io/images`. The image checks above therefore cover what the chart runs
unless `image.digest` is overridden. Compare the two on the chart you verified:

```bash
test "$(helm show values "oci://$CHART" | sed -n 's/^  digest: //p')" = "${IMAGE#*@}" &&
  echo "the chart's default image is $IMAGE"
```

### Release assets

`SHA256SUMS` lists every other asset of the release; `SHA256SUMS.sigstore.json` is its Sigstore
bundle.

```bash
gh release download "v$VERSION" --repo mahauber/agentgateway-portal
cosign verify-blob --bundle SHA256SUMS.sigstore.json --certificate-identity "$IDENTITY" \
  --certificate-oidc-issuer "$ISSUER" SHA256SUMS
sha256sum --check SHA256SUMS
```
