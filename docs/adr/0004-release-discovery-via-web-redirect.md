# Release discovery via github.com redirects, not the REST API

The updater (`internal/update`) finds the latest release by requesting
`https://github.com/jarovkipt/lanfirst/releases/latest` without following the redirect. The `302`
`Location` is `/jarovkipt/lanfirst/releases/tag/<tag>`, and the updater reads the tag from it. It
then builds tag-pinned asset URLs, `/releases/download/<tag>/<asset>`, and checks each one with a
non-following `HEAD`. A `302` means the asset exists; a `404` means it doesn't.

We moved off `GET api.github.com/repos/…/releases/latest` because unauthenticated REST calls share a
**60 requests/hour quota per public IP**. lanfirst itself checks about once a day. Other clients on the
same IP can still use up that quota: CLI tools, other machines behind the same NAT, or a VPN exit.
GitHub reports the exhausted quota as `403 Forbidden`, and users saw that as
"Update check failed: GitHub API: 403 Forbidden". The web redirect and release downloads don't
count against the API quota.

The updater no longer reads the release's asset list from JSON. It relies on the fixed asset names
`lanfirst-macos-arm64.tar.gz` and `checksums.txt`, which were already a hard contract with
`release.yml`. The `HEAD` probes keep the old guard against a release whose tag is visible before its
assets are uploaded.

Asset URLs are pinned to the discovered tag rather than `/releases/latest/download/…`. That way, a
release published between the check and the download can't mix a tarball from one version with
checksums from another.

## Trade-off

The `/releases/latest` redirect and the `/releases/download/<tag>/<name>` URLs are web URLs, not a
documented API contract. They have been stable for years and are widely relied on. If GitHub ever
changes them, `Check` fails closed with a clear error ("unexpected latest release redirect" or
"missing …") and never installs the wrong thing. The live test in `update_test.go`
(`LANFIRST_LIVE_TEST=1`) checks the contract against real GitHub.

We rejected authenticated API calls because they would mean shipping or managing a token in a desktop
app. We also rejected simply retrying on 403: the quota resets hourly, so a retry inside one click
wouldn't help.
