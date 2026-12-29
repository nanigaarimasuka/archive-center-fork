package httpapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/risulongmemory/archive-center-go/internal/config"
	"github.com/risulongmemory/archive-center-go/internal/packageupdate"
)

// updateWorld is an installed package 3.9.9 and the GitHub it asks.
type updateWorld struct {
	srv     *Server
	root    string // The installed package.
	release string // What GitHub answers for the latest release.
	status  int
	asset   func() (*http.Response, error)
	asked   []string
	stopped []int
}

func newUpdateWorld(t *testing.T) *updateWorld {
	t.Helper()
	name := updateTestAssetName("4.2.0", detectUpdatePlatform(runtime.GOOS, runtime.GOARCH))
	zipped := compatibleUpdateTestZip(t, "4.2.0")
	w := &updateWorld{root: t.TempDir(), status: 200, asset: func() (*http.Response, error) { return bytesResponse(200, zipped) }}
	w.release = fmt.Sprintf(`{"tag_name": "v4.2.0", "name": "Four", "html_url": "https://example.test/r", "prerelease": true, "published_at": "2026-12-01", "assets": [{"name": %q, "browser_download_url": " https://example.test/p.zip ", "size": 7}]}`, name)
	installVerifiedUpdateHelper(t, w.root)
	cfg := config.Default()
	cfg.BuildVersion = " 3.9.9 "
	cfg.UpdateStagingDir = filepath.Join(w.root, ".updates")
	w.srv = NewServer(cfg)
	w.srv.RequestShutdown = func(code int) { w.stopped = append(w.stopped, code) }
	before := updateHTTPClient
	t.Cleanup(func() { updateHTTPClient = before })
	updateHTTPClient = &http.Client{Transport: updateRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		w.asked = append(w.asked, r.URL.String())
		if r.Header.Get("User-Agent") != "Archive-Center-Updater" || !strings.HasPrefix(r.Header.Get("Accept"), "application/vnd.github+json") {
			t.Errorf("asked with %v", r.Header)
		}
		if r.URL.Host == "api.github.com" {
			return textResponse(w.status, w.release)
		}
		return w.asset()
	})}
	return w
}

func (w *updateWorld) call(t *testing.T, method, path, body string) (int, map[string]any) {
	t.Helper()
	mux := http.NewServeMux()
	w.srv.registerUpdateRoutes(mux)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(body)))
	var answer map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil {
		t.Fatalf("%s %s: %q", method, path, rec.Body)
	}
	return rec.Code, answer
}

// left are the files in the staging directory.
func (w *updateWorld) left(t *testing.T) (names []string) {
	t.Helper()
	base := filepath.Join(w.root, ".updates")
	_ = filepath.WalkDir(base, func(path string, entry os.DirEntry, err error) error {
		if err == nil && !entry.IsDir() {
			rel, _ := filepath.Rel(base, path)
			names = append(names, filepath.ToSlash(rel))
		}
		return nil
	})
	return names
}

func mustWrite(t *testing.T, path, text string) {
	t.Helper()
	if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o755), os.WriteFile(path, []byte(text), 0o600)); err != nil {
		t.Fatal(err)
	}
}

func TestUpdateStatusTellsWhatIsGoingOn(t *testing.T) {
	const waiting = `{"current_version": " 1.0 ", "target_version": "2.0"}`
	for _, test := range []struct{ pending, state, want string }{
		{"", "", "200 idle <nil> <nil>"},
		{waiting, "", "200 pending_next_start 1.0 2.0"},
		{waiting, `{"status": "committed", "target_version": "9"}`, "200 pending_next_start 1.0 2.0"},
		{waiting, `{"status": " applying ", "current_version": "3", "target_version": "4"}`, "200 applying 3 4"},
		{waiting, `{"status": "applied_pending_health", "current_version": " "}`, "200 applied_pending_health <nil> <nil>"},
		{"", `{"status": "rolled_back", "target_version": "4"}`, "200 rolled_back <nil> 4"},
		{"", `{"target_version": "4"}`, "200 idle <nil> <nil>"},
		{"null", "null", "200 idle <nil> <nil>"},
		{"{", "", "500 update_status_read_failed pending-update.json"},
		{waiting, "[1]", "500 update_status_read_failed update-state.json"},
		{"folder", "", "500 update_status_read_failed pending-update.json"},
	} {
		w := newUpdateWorld(t)
		for name, text := range map[string]string{"pending-update.json": test.pending, "update-state.json": test.state} {
			path := filepath.Join(w.root, ".updates", name)
			switch text {
			case "":
			case "folder":
				mustWrite(t, filepath.Join(path, "x"), "")
			default:
				mustWrite(t, path, text)
			}
		}
		code, answer := w.call(t, "GET", "/update/status", "")
		got := fmt.Sprint(code, " ", answer["status"], " ", answer["current_version"], " ", answer["target_version"])
		if code != 200 {
			file, _, _ := strings.Cut(answer["error"].(string), ":")
			got = fmt.Sprint(code, " ", answer["code"], " ", file)
		} else if answer["apply_supported"] != true || answer["policy_version"] != "update-status.v1" || (answer["pending"] != nil) != (test.pending == waiting) {
			t.Errorf("%+v: %v", test, answer)
		}
		if got != test.want {
			t.Errorf("%+v: %s", test, got)
		}
	}
	w := newUpdateWorld(t)
	w.srv.RequestShutdown = nil
	if _, answer := w.call(t, "GET", "/update/status", ""); answer["apply_supported"] != false {
		t.Errorf("not managed: %v", answer)
	}
}

func TestUpdateRequestsAreChecked(t *testing.T) {
	routes := map[string][2]string{"check": {"GET", "update checks are disabled"}, "download": {"POST", "update downloads are disabled"}, "apply": {"POST", "updates are disabled"}}
	for route, want := range routes {
		w := newUpdateWorld(t)
		ask := func(version, platform string) string {
			path, body := "/update/"+route, fmt.Sprintf(`{"current_version": %q, "platform": %q}`, version, platform)
			if route == "check" {
				path += "?current_version=" + version + "&platform=" + platform
			}
			code, answer := w.call(t, want[0], path, body)
			return fmt.Sprint(code, " ", answer["code"], " ", answer["error"])
		}
		other := otherSupportedUpdatePlatform(detectUpdatePlatform(runtime.GOOS, runtime.GOARCH))
		if got := ask("3.9.8", ""); !strings.HasPrefix(got, "400 ") || !strings.HasSuffix(got, "current_version must match the running backend version") {
			t.Errorf("%s of another version: %s", route, got)
		}
		if got := ask("", other); !strings.HasPrefix(got, "400 update_platform_mismatch") {
			t.Errorf("%s for another system: %s", route, got)
		}
		if got := ask("3.9.9", "amiga"); !strings.HasPrefix(got, "400 update_platform_unsupported") {
			t.Errorf("%s for an unknown system: %s", route, got)
		}
		if len(w.asked) != 0 {
			t.Errorf("%s asked %v", route, w.asked)
		}
		w.status, w.release = 404, " gone "
		if got := ask("3.9.9", ""); got != "502 update_check_failed github latest release returned 404: gone" {
			t.Errorf("%s without a release: %s", route, got)
		}
		if route != "check" {
			if code, answer := w.call(t, "POST", "/update/"+route, "{"); code != 400 || !strings.HasPrefix(answer["error"].(string), "invalid update "+route+" request: ") {
				t.Errorf("%s of nonsense: %d %v", route, code, answer)
			}
			if code, _ := w.call(t, "POST", "/update/"+route, `{"platform": "`+strings.Repeat("a", 1<<20)+`"}`); code != 400 {
				t.Errorf("%s of too much: %d", route, code)
			}
		}
		w.srv.Cfg.UpdateEnabled = false
		if got := ask("", ""); got != "503 update_disabled "+want[1] {
			t.Errorf("%s turned off: %s", route, got)
		}
		if len(w.left(t)) != 0 || len(w.stopped) != 0 {
			t.Errorf("%s left %v and stopped %v", route, w.left(t), w.stopped)
		}
	}
}

func TestUpdateCheckTellsWhyNot(t *testing.T) {
	platform := detectUpdatePlatform(runtime.GOOS, runtime.GOARCH)
	for name, test := range map[string]struct {
		change func(*testing.T, *updateWorld)
		want   string // Compatibility, then the beginning of the reason.
	}{
		"there is one":            {func(*testing.T, *updateWorld) {}, "compatible candidate package passed"},
		"same version":            {func(t *testing.T, w *updateWorld) { w.srv.Cfg.BuildVersion = "4.2.0" }, "not_newer the latest release is not newer"},
		"started by hand":         {func(t *testing.T, w *updateWorld) { w.srv.RequestShutdown = nil }, "managed_launcher_unavailable the backend was not started"},
		"nothing for this system": {func(t *testing.T, w *updateWorld) { w.release = `{"tag_name": "4.2.0"}` }, "platform_asset_missing the release does not contain"},
		"no helper":               {func(t *testing.T, w *updateWorld) { _ = os.Remove(filepath.Join(w.root, packageupdate.ManifestName)) }, "apply_helper_unavailable installed update helper validation failed: "},
		"another folder":          {func(t *testing.T, w *updateWorld) { w.srv.Cfg.UpdateStagingDir = w.root }, "apply_helper_unavailable update staging directory must be the package .updates directory"},
		"lost download":           {func(t *testing.T, w *updateWorld) { w.asset = func() (*http.Response, error) { return nil, errBroken } }, `preflight_failed Get "https://example.test/p.zip": disk full`},
		"refused download": {func(t *testing.T, w *updateWorld) {
			w.asset = func() (*http.Response, error) { return textResponse(403, " no ") }
		}, "preflight_failed asset download returned 403: no"},
		"no temporary folder": {func(t *testing.T, w *updateWorld) {
			for _, key := range []string{"TMP", "TEMP", "TMPDIR"} {
				t.Setenv(key, filepath.Join(w.root, "missing"))
			}
		}, "preflight_failed "},
	} {
		t.Run(name, func(t *testing.T) {
			w := newUpdateWorld(t)
			test.change(t, w)
			code, answer := w.call(t, "GET", "/update/check", "")
			got := fmt.Sprint(answer["compatibility_status"], " ", answer["compatibility_reason"])
			if code != 200 || !strings.HasPrefix(got, test.want) || answer["update_available"] != (name == "there is one") {
				t.Errorf("%s: %d %v", name, code, answer)
			}
			if answer["latest_version"] != "4.2.0" || answer["platform"] != platform || answer["runtime_os"] != runtime.GOOS || answer["status"] != "ok" ||
				(answer["download_supported"] == true) != (name != "nothing for this system") || (answer["compatible_asset_note"] != nil) != (name == "nothing for this system") {
				t.Errorf("%s: %v", name, answer)
			}
			if len(w.left(t)) != 0 {
				t.Errorf("%s left %v", name, w.left(t))
			}
			if name != "there is one" && name != "no temporary folder" {
				// What the check refuses the others do not do either.
				status := answer["compatibility_status"]
				if status == "not_newer" {
					status = "update_not_newer"
				}
				code, refused := w.call(t, "POST", "/update/download", "")
				if code != 409 || refused["code"] != status || refused["error"] != answer["compatibility_reason"] {
					t.Errorf("download, %s: %d %v", name, code, refused)
				}
				if code, _ := w.call(t, "POST", "/update/apply", ""); code < 400 || len(w.stopped) != 0 {
					t.Errorf("apply, %s: %d, stopped %v", name, code, w.stopped)
				}
			}
		})
	}
	w := newUpdateWorld(t)
	w.asset = func() (*http.Response, error) { return textResponse(200, "no package") }
	if _, answer := w.call(t, "GET", "/update/check", ""); !strings.HasPrefix(answer["compatibility_status"].(string), "preflight_") || answer["compatibility_status"] == "preflight_failed" {
		t.Errorf("not a package: %v", answer)
	}
	w = newUpdateWorld(t)
	_, answer := w.call(t, "GET", "/update/check?current_version=3.9.9&platform="+platform, "")
	if answer["release_tag"] != "v4.2.0" || answer["release_name"] != "Four" || answer["release_url"] != "https://example.test/r" || answer["release_prerelease"] != true || answer["release_published_at"] != "2026-12-01" || answer["current_version"] != "3.9.9" {
		t.Errorf("the release: %v", answer)
	}
}

// answersInTurn gives the first answers in order and the last one from then on.
func answersInTurn(answers ...func() (*http.Response, error)) func() (*http.Response, error) {
	return func() (*http.Response, error) {
		answer := answers[0]
		if len(answers) > 1 {
			answers = answers[1:]
		}
		return answer()
	}
}

func TestUpdateDownloadKeepsAllOrNothing(t *testing.T) {
	w := newUpdateWorld(t)
	name := updateTestAssetName("4.2.0", detectUpdatePlatform(runtime.GOOS, runtime.GOARCH))
	if code, answer := w.call(t, "POST", "/update/download", `{"asset_name": "other.zip"}`); code != 400 || answer["error"] != "requested update asset is not part of the latest release" {
		t.Errorf("another file: %d %v", code, answer)
	}
	good := w.asset
	w.asset = answersInTurn(good, func() (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(io.MultiReader(strings.NewReader("half"), brokenReader{}))}, nil
	})
	if code, answer := w.call(t, "POST", "/update/download", ""); code != 502 || answer["code"] != "update_download_failed" || answer["error"] != "disk full" || len(w.left(t)) != 0 {
		t.Errorf("cut off: %d %v, left %v", code, answer, w.left(t))
	}
	w.asset = good
	code, answer := w.call(t, "POST", "/update/download", `{"asset_name": "`+name+`"}`)
	staged := filepath.Join(w.root, ".updates", "4.2.0", name)
	if want := []string{"4.2.0/" + name, "pending-update.json"}; code != 200 || answer["staged_path"] != staged || !slices.Equal(w.left(t), want) {
		t.Errorf("%d %v, left %v", code, answer, w.left(t))
	}
	// A folder in the place of the order: nothing is announced as ready.
	pending := filepath.Join(w.root, ".updates", "pending-update.json")
	if err := os.Remove(pending); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(pending, "x"), "")
	if code, answer := w.call(t, "POST", "/update/apply", ""); code != 502 || answer["code"] != "update_download_failed" || len(w.stopped) != 0 {
		t.Errorf("order not kept: %d %v, stopped %v", code, answer, w.stopped)
	}
}

type brokenReader struct{}

func (brokenReader) Read([]byte) (int, error) { return 0, errBroken }

func TestDownloadedAssetReplacesOnlyWhenComplete(t *testing.T) {
	w := newUpdateWorld(t)
	w.asset = func() (*http.Response, error) { return textResponse(200, "12345") }
	get := func(name, address, dir string) string {
		target, size, err := w.srv.downloadUpdateAsset(t.Context(), updateAssetInfo{Name: name, DownloadURL: address}, dir)
		if err != nil {
			return errorString(err)
		}
		data, _ := os.ReadFile(target)
		return fmt.Sprint(filepath.Base(target), " ", size, " ", string(data))
	}
	const address = "https://example.test/p"
	dir := filepath.Join(t.TempDir(), "new", "folder")
	for limit, want := range map[int64]string{0: "a.zip 5 12345", -1: "a.zip 5 12345", 5: "a.zip 5 12345", 4: "download exceeded configured limit"} {
		w.srv.Cfg.UpdateMaxDownloadBytes = limit
		if got := get(`..\x/a.zip`, address, dir); got != want {
			t.Errorf("limit %d: %s", limit, got)
		}
	}
	entries, _ := os.ReadDir(dir)
	if data, _ := os.ReadFile(filepath.Join(dir, "a.zip")); len(entries) != 1 || string(data) != "12345" {
		t.Errorf("after a refused one: %v %q", entries, data)
	}
	w.srv.Cfg.UpdateMaxDownloadBytes = 0
	for _, name := range []string{"", " . ", "..", "a/..", "/", `\`} {
		if got := get(name, address, dir); got != "invalid update asset filename" {
			t.Errorf("%q: %s", name, got)
		}
	}
	for _, wrong := range []string{"", "http://example.test/p", "https://", "https:///p", "ftp://x/p", "://", "p.zip"} {
		if got := get("a.zip", wrong, dir); got != "asset download needs an HTTPS address" {
			t.Errorf("%q: %s", wrong, got)
		}
	}
	mustWrite(t, filepath.Join(dir, "file"), "")
	mustWrite(t, filepath.Join(dir, "b.tmp", "x"), "")
	mustWrite(t, filepath.Join(dir, "c", "x"), "")
	for name, in := range map[string]string{"a.zip": filepath.Join(dir, "file"), "b": dir, "c": dir} {
		if _, _, err := w.srv.downloadUpdateAsset(t.Context(), updateAssetInfo{Name: name, DownloadURL: address}, in); err == nil {
			t.Errorf("%s was saved in %s", name, in)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "c.tmp")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("c.tmp is left: %v", err)
	}
}

func TestStagedUpdateWithoutHelper(t *testing.T) {
	w := newUpdateWorld(t)
	w.srv.Cfg.UpdateStagingDir = filepath.Join(w.root, "elsewhere")
	staged, err := w.srv.downloadAndStageUpdateAsset(t.Context(), "1", " .. ", updateAssetInfo{Name: "a.zip", DownloadURL: "https://example.test/p"})
	if err != nil || staged["apply_supported"] != false || staged["pending_path"] != "" || staged["next_step"] != "manual_apply_or_install_updater_helper" || staged["staging_directory"] != filepath.Join(w.root, "elsewhere", "latest") {
		t.Errorf("%v %v", staged, err)
	}
}

type plainWriter struct{ http.ResponseWriter }

func TestUpdateApplyStopsOnlyAfterTheAnswer(t *testing.T) {
	w := newUpdateWorld(t)
	rec := httptest.NewRecorder()
	w.srv.handleUpdateApply(plainWriter{rec}, httptest.NewRequest("POST", "/", nil))
	if rec.Code != 500 || !strings.Contains(rec.Body.String(), "update_ack_flush_unsupported") || len(w.asked) != 0 {
		t.Errorf("no flush: %d %s", rec.Code, rec.Body)
	}
	// Which file is asked for does not matter when applying.
	code, answer := w.call(t, "POST", "/update/apply", `{"asset_name": "other.zip"}`)
	want := map[string]any{"status": "accepted", "policy_version": "update-apply.v1", "runtime_os": runtime.GOOS, "runtime_arch": runtime.GOARCH, "apply_timing": "after_backend_exit", "shutdown_requested": true, "next_step": "managed_launcher_apply_pending_update", "platform": detectUpdatePlatform(runtime.GOOS, runtime.GOARCH), "exit_code": float64(UpdateApplyExitCode)}
	for key, value := range want {
		if answer[key] != value {
			t.Errorf("%s: %v, want %v", key, answer[key], value)
		}
	}
	if code != 200 || !slices.Equal(w.stopped, []int{UpdateApplyExitCode}) {
		t.Errorf("%d, stopped %v", code, w.stopped)
	}
}

func TestLatestReleaseIsUnderstood(t *testing.T) {
	w := newUpdateWorld(t)
	for release, want := range map[string]string{
		"{":                  "unexpected EOF",
		`{"tag_name": " "}`:  "github latest release response had no tag_name",
		`{"tag_name": "v1"}`: "",
	} {
		w.release = release
		if _, err := fetchGitHubLatestRelease(t.Context(), "a/b"); errorString(err) != want && !(err == nil && want == "") {
			t.Errorf("%s: %v", release, err)
		}
	}
	for _, status := range []int{199, 300} {
		w.status = status
		if _, err := fetchGitHubLatestRelease(t.Context(), "a/b"); err == nil {
			t.Errorf("status %d was fine", status)
		}
	}
	w.srv.Cfg.UpdateGitHubRepo = "a/b/c"
	if code, answer := w.call(t, "GET", "/update/check", ""); code != 502 || answer["error"] != `invalid update repository "a/b/c"` {
		t.Errorf("%d %v", code, answer)
	}
}

func TestUpdatePlatforms(t *testing.T) {
	systems := map[string]string{"windows/amd64": "windows-x64", "windows/arm64": "windows-arm64", "linux/amd64": "linux-x64", "linux/arm64": "linux-arm64", "darwin/amd64": "macos-intel", "darwin/arm64": "macos-apple-silicon", "android/arm64": "termux-arm64"}
	other := map[string][]string{
		"windows-x64": {"windows", "win", "win32", "win64", "Windows_AMD64", "windows-x86-64"}, "windows-arm64": {"windows-aarch64"},
		"linux-x64": {"linux", "linux-amd64", "linux-x86-64"}, "linux-arm64": {"linux-aarch64"},
		"macos-intel": {"darwin-amd64", "macos-amd64", "macos-x64"}, "macos-apple-silicon": {"darwin-arm64", "macos-arm64", "macos-silicon"},
		"termux-arm64": {"android-arm64", "termux", "termux-aarch64"},
	}
	platforms := slices.Sorted(maps.Values(systems))
	var assets []githubAssetRecord
	for _, platform := range platforms {
		assets = append(assets, githubAssetRecord{Name: updateTestAssetName("4.2", platform), Size: 3, BrowserDownloadURL: platform})
	}
	for system, platform := range systems {
		goos, arch, _ := strings.Cut(system, "/")
		for _, supplied := range append([]string{"", " ", " " + platform + " ", strings.ToUpper(platform)}, other[platform]...) {
			if got, err := authoritativeUpdatePlatform(supplied, " "+strings.ToUpper(goos), arch); got != platform || err != nil {
				t.Errorf("%q on %s: %s %v", supplied, system, got, err)
			}
		}
		if got := selectUpdateAsset(platform, assets); got == nil || got.DownloadURL != platform || got.Size != 3 || got.Name != updateTestAssetName("4.2", platform) {
			t.Errorf("%s: %+v", platform, got)
		}
	}
	if _, err := authoritativeUpdatePlatform("", "plan9", "386"); !errors.Is(err, errUpdatePlatformUnsupported) {
		t.Errorf("plan9: %v", err)
	}
	if got := selectUpdateAsset("plan9-386", assets); got != nil {
		t.Errorf("plan9: %+v", got)
	}
	if got := selectUpdateAsset("linux-x64", []githubAssetRecord{{Name: "Linux x64.tar.gz"}, {Name: "Linux x64 full.ZIP"}}); got == nil || got.Name != "Linux x64 full.ZIP" {
		t.Errorf("the full package: %+v", got)
	}
	if assetMatchesPlatform("windows aarch64 package.zip", "windows-x64") || assetMatchesPlatform("windows installer.zip", "windows-x64") || assetMatchesPlatform("windows arm64.zip", "windows-arm64") {
		t.Error("a Windows file that is no package for it")
	}
}

func TestRuntimeDistribution(t *testing.T) {
	file := filepath.Join(t.TempDir(), "os-release")
	for text, want := range map[string]string{"NAME=x\nBROKEN\n ID = no\nID=\"Ubuntu\"\nID=second": "ubuntu", "ID= Alpine ": "alpine", "NAME=x": "", "": ""} {
		mustWrite(t, file, text)
		if got := detectRuntimeDistribution("linux", file); got != want {
			t.Errorf("%q: %q", text, got)
		}
		if got := detectRuntimeDistribution("windows", file); got != "" {
			t.Errorf("Windows: %q", got)
		}
	}
	if got := detectRuntimeDistribution("linux", file+"x"); got != "" {
		t.Errorf("unknown: %q", got)
	}
}

func TestVersionsInOrder(t *testing.T) {
	ordered := []string{"", "0.0.1", "1.2.3-1", "1.2.3-2", "1.2.3-10", "1.2.3-alpha", "1.2.3-beta", "1.2.3-beta.1", "1.2.3-rc1", "1.2.3-rc1.fix", "1.2.3-rc2", "1.2.3", "1.2.4", "1.3", "2"}
	for i, a := range ordered {
		for j, b := range ordered {
			want := 0
			if i < j {
				want = -1
			} else if i > j {
				want = 1
			}
			if got := compareVersions(a, b); got != want {
				t.Errorf("%q and %q: %d, want %d", a, b, got, want)
			}
		}
	}
	for _, same := range [][2]string{{"v1.2.3", "1.2.3"}, {" V1.2.3 ", "refs/tags/v1.2.3"}, {"1.2.3+build", "1.2.3"}, {"1.2.3 final", "1.2.3"}, {"1.2.3-RC1+7", "1.2.3-rc1"}, {"1.2.3.9", "1.2.3"}, {"1.2x.3", "1.2.3"}} {
		if got := compareVersions(same[0], same[1]); got != 0 {
			t.Errorf("%q: %d", same, got)
		}
	}
}

func TestStagingFolderDefault(t *testing.T) {
	s := NewServer(config.Default())
	s.Cfg.UpdateStagingDir = " "
	here, _ := os.Getwd()
	if got := s.updateStagingRoot(); got != filepath.Join(here, ".updates") {
		t.Error(got)
	}
}

func TestDataFileIsReplacedAtOnce(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "new", "a.json")
	for _, text := range []string{"one", "two"} {
		if err := writeDataFileAtomic(path, []byte(text)); err != nil {
			t.Fatal(err)
		}
		if data, _ := os.ReadFile(path); string(data) != text {
			t.Errorf("%q", data)
		}
	}
	mustWrite(t, filepath.Join(dir, "new", "folder", "x"), "")
	for _, wrong := range []string{filepath.Join(path, "below", "a"), filepath.Join(dir, "new", "folder")} {
		if err := writeDataFileAtomic(wrong, nil); err == nil {
			t.Errorf("%s was written", wrong)
		}
	}
	entries, _ := os.ReadDir(filepath.Join(dir, "new"))
	if len(entries) != 2 {
		t.Errorf("left: %v", entries)
	}
}
