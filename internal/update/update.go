// Package update implements the self-update channel for lanfirst: it finds the
// project's latest GitHub release, downloads and checksum-verifies the release
// tarball, and hands off to the bundled installer script (which handles the
// privileged parts and process restarts).
//
// Release discovery goes through github.com's web redirects, not the REST API:
// unauthenticated API calls share a 60/hour per-IP quota that other clients on
// the same network can exhaust, and GitHub reports that as 403 (ADR 0004).
package update

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"golang.org/x/mod/semver"

	"github.com/jarovkipt/lanfirst/internal/version"
)

const (
	repo          = "jarovkipt/lanfirst"
	assetName     = "lanfirst-macos-arm64.tar.gz"
	checksumsName = "checksums.txt"
)

// webBase is a var so tests can point Check at an httptest server.
var webBase = "https://github.com"

// noRedirect reports redirects instead of following them: Check reads the
// release tag from /releases/latest's Location, and probes assets without
// chasing the signed object-store URL. Downloads in apply.go use
// http.DefaultClient, which does follow redirects.
var noRedirect = &http.Client{
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// Release describes the latest published GitHub release.
type Release struct {
	Tag          string // e.g. "v0.2.0"
	TarballURL   string // tag-pinned download URL of the macOS tarball asset
	ChecksumsURL string // tag-pinned download URL of checksums.txt
}

// Check finds the latest GitHub release via github.com's
// /releases/latest redirect (no REST API, so no 60/h per-IP quota). The repo
// is public, so no auth is needed; callers should pass a ctx with a short
// timeout. Returns an error if the release is missing the expected assets.
func Check(ctx context.Context) (*Release, error) {
	resp, err := do(ctx, http.MethodGet, fmt.Sprintf("%s/%s/releases/latest", webBase, repo))
	if err != nil {
		return nil, err
	}
	resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return nil, errors.New("no published release found")
	case !isRedirect(resp.StatusCode):
		return nil, fmt.Errorf("GitHub: %s", resp.Status)
	}
	loc, err := resp.Location()
	if err != nil {
		return nil, fmt.Errorf("GitHub: latest release redirect: %w", err)
	}
	tag, err := tagFromPath(loc)
	if err != nil {
		return nil, err
	}
	if !semver.IsValid(tag) {
		return nil, fmt.Errorf("release tag %q is not valid semver", tag)
	}

	r := &Release{Tag: tag, TarballURL: assetURL(tag, assetName), ChecksumsURL: assetURL(tag, checksumsName)}
	for _, u := range []string{r.TarballURL, r.ChecksumsURL} {
		ok, err := assetExists(ctx, u)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, fmt.Errorf("release %s is missing %s or %s", r.Tag, assetName, checksumsName)
		}
	}
	return r, nil
}

// tagFromPath extracts <tag> from a /<repo>/releases/tag/<tag> redirect target.
func tagFromPath(loc *url.URL) (string, error) {
	prefix := "/" + repo + "/releases/tag/"
	tag, ok := strings.CutPrefix(loc.Path, prefix)
	if !ok || tag == "" || strings.Contains(tag, "/") {
		return "", fmt.Errorf("GitHub: unexpected latest release redirect to %s", loc.Redacted())
	}
	return tag, nil
}

func assetURL(tag, name string) string {
	return fmt.Sprintf("%s/%s/releases/download/%s/%s", webBase, repo, url.PathEscape(tag), name)
}

// assetExists probes a release download URL without following it: github.com
// answers 302 (to the object store) when the asset exists and 404 when not.
func assetExists(ctx context.Context, u string) (bool, error) {
	resp, err := do(ctx, http.MethodHead, u)
	if err != nil {
		return false, err
	}
	resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusOK || isRedirect(resp.StatusCode):
		return true, nil
	case resp.StatusCode == http.StatusNotFound:
		return false, nil
	default:
		return false, fmt.Errorf("GitHub: HEAD %s: %s", u, resp.Status)
	}
}

func do(ctx context.Context, method, u string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, u, nil)
	if err != nil {
		return nil, err
	}
	ua := "lanfirst/dev"
	if t := version.ReleaseTag(); t != "" {
		ua = "lanfirst/" + t
	}
	req.Header.Set("User-Agent", ua)
	return noRedirect.Do(req)
}

func isRedirect(code int) bool { return code >= 300 && code < 400 }

// IsNewer reports whether r is newer than the running build. currentTag == ""
// means a dev/source build, which is never auto-flagged — the manual check
// path handles offering the release channel to dev builds.
func IsNewer(currentTag string, r *Release) bool {
	if currentTag == "" || !semver.IsValid(currentTag) {
		return false
	}
	return semver.Compare(r.Tag, currentTag) > 0
}
