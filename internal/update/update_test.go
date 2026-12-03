package update

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"strings"
	"testing"
	"time"
)

func TestIsNewer(t *testing.T) {
	rel := func(tag string) *Release { return &Release{Tag: tag} }
	tests := []struct {
		name    string
		current string
		release string
		want    bool
	}{
		{"dev build never flagged", "", "v1.0.0", false},
		{"invalid current tag", "abc1234-dirty", "v1.0.0", false},
		{"equal", "v0.1.0", "v0.1.0", false},
		{"older release", "v0.2.0", "v0.1.0", false},
		{"newer patch", "v0.1.0", "v0.1.1", true},
		{"newer minor", "v0.1.9", "v0.2.0", true},
		{"newer major", "v0.9.0", "v1.0.0", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := IsNewer(tt.current, rel(tt.release)); got != tt.want {
				t.Errorf("IsNewer(%q, %q) = %v, want %v", tt.current, tt.release, got, tt.want)
			}
		})
	}
}

// fakeGitHub mimics github.com's release URLs: /releases/latest redirects (with
// a relative Location) to latestLoc unless latestStatus overrides it, and
// asset downloads answer 302 unless listed in missing.
func fakeGitHub(t *testing.T, latestStatus int, latestLoc string, missing ...string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/"+repo+"/releases/latest":
			if latestStatus != 0 {
				w.WriteHeader(latestStatus)
				return
			}
			http.Redirect(w, r, latestLoc, http.StatusFound)
		case strings.HasPrefix(r.URL.Path, "/"+repo+"/releases/download/"):
			if r.Method != http.MethodHead {
				t.Errorf("asset probe used %s, want HEAD", r.Method)
			}
			for _, m := range missing {
				if path.Base(r.URL.Path) == m {
					http.NotFound(w, r)
					return
				}
			}
			http.Redirect(w, r, "https://objects.example.com/blob", http.StatusFound)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	orig := webBase
	webBase = srv.URL
	t.Cleanup(func() { webBase = orig })
}

func TestCheck(t *testing.T) {
	fakeGitHub(t, 0, "/"+repo+"/releases/tag/v0.2.0")

	r, err := Check(context.Background())
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	if r.Tag != "v0.2.0" {
		t.Errorf("Tag = %q, want v0.2.0", r.Tag)
	}
	if want := webBase + "/" + repo + "/releases/download/v0.2.0/lanfirst-macos-arm64.tar.gz"; r.TarballURL != want {
		t.Errorf("TarballURL = %q, want %q", r.TarballURL, want)
	}
	if want := webBase + "/" + repo + "/releases/download/v0.2.0/checksums.txt"; r.ChecksumsURL != want {
		t.Errorf("ChecksumsURL = %q, want %q", r.ChecksumsURL, want)
	}
}

func TestCheckErrors(t *testing.T) {
	tests := []struct {
		name         string
		latestStatus int
		latestLoc    string
		missing      []string
		wantErr      string
	}{
		{"missing checksums", 0, "/" + repo + "/releases/tag/v0.2.0", []string{checksumsName}, "missing"},
		{"missing tarball", 0, "/" + repo + "/releases/tag/v0.2.0", []string{assetName}, "missing"},
		{"no release", http.StatusNotFound, "", nil, "no published release"},
		{"no redirect", http.StatusOK, "", nil, "200 OK"},
		{"rate limited", http.StatusForbidden, "", nil, "403"},
		{"non-tag redirect", 0, "/login", nil, "unexpected latest release redirect"},
		{"non-semver tag", 0, "/" + repo + "/releases/tag/nightly", nil, "not valid semver"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fakeGitHub(t, tt.latestStatus, tt.latestLoc, tt.missing...)
			_, err := Check(context.Background())
			if err == nil {
				t.Fatal("Check succeeded, want error")
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("error = %q, want it to contain %q", err, tt.wantErr)
			}
		})
	}
}

// TestCheckLive hits the real github.com; run it by hand with
// LANFIRST_LIVE_TEST=1 go test ./internal/update -run TestCheckLive -v
func TestCheckLive(t *testing.T) {
	if os.Getenv("LANFIRST_LIVE_TEST") != "1" {
		t.Skip("set LANFIRST_LIVE_TEST=1 to query real GitHub")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	r, err := Check(ctx)
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	t.Logf("latest release %s\n  %s\n  %s", r.Tag, r.TarballURL, r.ChecksumsURL)
}
