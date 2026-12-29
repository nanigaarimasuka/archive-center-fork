package httpapi

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/risulongmemory/archive-center-go/internal/packageupdate"
)

var updateHTTPClient = http.DefaultClient

var (
	errUpdatePlatformUnsupported = errors.New("update platform is unsupported")
	errUpdatePlatformMismatch    = errors.New("requested update platform does not match the running backend")
)

type githubReleaseResponse struct {
	TagName     string              `json:"tag_name"`
	Name        string              `json:"name"`
	HTMLURL     string              `json:"html_url"`
	Draft       bool                `json:"draft"`
	Prerelease  bool                `json:"prerelease"`
	PublishedAt string              `json:"published_at"`
	Assets      []githubAssetRecord `json:"assets"`
}

type githubAssetRecord struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
	Size               int64  `json:"size"`
	ContentType        string `json:"content_type"`
}

type updateAssetInfo struct {
	Name        string `json:"name"`
	Size        int64  `json:"size"`
	DownloadURL string `json:"download_url,omitempty"`
}

type updateCheckResult struct {
	Status              string           `json:"status"`
	PolicyVersion       string           `json:"policy_version"`
	Repository          string           `json:"repository"`
	Channel             string           `json:"channel"`
	CurrentVersion      string           `json:"current_version"`
	LatestVersion       string           `json:"latest_version"`
	UpdateAvailable     bool             `json:"update_available"`
	Platform            string           `json:"platform"`
	RuntimeOS           string           `json:"runtime_os"`
	RuntimeArch         string           `json:"runtime_arch"`
	Distribution        string           `json:"distribution,omitempty"`
	SelectedAsset       *updateAssetInfo `json:"selected_asset,omitempty"`
	ApplySupported      bool             `json:"apply_supported"`
	DownloadSupported   bool             `json:"download_supported"`
	ReleaseTag          string           `json:"release_tag"`
	ReleaseName         string           `json:"release_name"`
	ReleaseURL          string           `json:"release_url"`
	ReleasePrerelease   bool             `json:"release_prerelease"`
	ReleasePublishedAt  string           `json:"release_published_at"`
	CompatibleAssetNote string           `json:"compatible_asset_note,omitempty"`
	CompatibilityStatus string           `json:"compatibility_status"`
	CompatibilityReason string           `json:"compatibility_reason,omitempty"`
}

type updateDownloadRequest struct {
	CurrentVersion string `json:"current_version"`
	Platform       string `json:"platform"`
	AssetName      string `json:"asset_name"`
}

type pendingPackageUpdate struct {
	ContractVersion string   `json:"contract_version"`
	CurrentVersion  string   `json:"current_version"`
	TargetVersion   string   `json:"target_version"`
	AssetPath       string   `json:"asset_path"`
	RequiredFiles   []string `json:"required_files,omitempty"`
}

func (s *Server) registerUpdateRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /update/check", s.handleUpdateCheck)
	mux.HandleFunc("POST /update/download", s.handleUpdateDownload)
	mux.HandleFunc("POST /update/apply", s.handleUpdateApply)
	mux.HandleFunc("GET /update/status", s.handleUpdateStatus)
}

func (s *Server) handleUpdateStatus(w http.ResponseWriter, _ *http.Request) {
	root := s.updateStagingRoot()
	out := map[string]any{
		"status":          "idle",
		"policy_version":  "update-status.v1",
		"apply_supported": s.updateApplySupported(),
	}
	files := map[string]map[string]any{}
	for name, file := range map[string]string{"pending": "pending-update.json", "state": "update-state.json"} {
		data, err := os.ReadFile(filepath.Join(root, file))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		var value map[string]any
		if err == nil {
			err = json.Unmarshal(data, &value)
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "update_status_read_failed", file+": "+err.Error())
			return
		}
		files[name], out[name] = value, value
	}
	// An update that is being applied comes before one that waits, and that
	// before how the last one ended.
	source, state := files["state"], stringFromMap(files["state"], "status")
	if pending := files["pending"]; pending != nil && state != "applying" && state != "applied_pending_health" {
		source, state = pending, "pending_next_start"
	}
	if state != "" {
		out["status"] = state
		for _, key := range []string{"current_version", "target_version"} {
			if version := stringFromMap(source, key); version != "" {
				out[key] = version
			}
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// updateRequested tells whether updates can be asked for here. If not it has
// answered why.
func (s *Server) updateRequested(w http.ResponseWriter, what string) bool {
	if refuseForkUpdate(w) {
		return false
	}
	if !s.Cfg.UpdateEnabled {
		writeError(w, http.StatusServiceUnavailable, "update_disabled", what+" are disabled")
		return false
	}
	return true
}

// readUpdateRequest reads what is asked for; an empty body asks for nothing
// special. If ok is false it has answered with what is wrong.
func (s *Server) readUpdateRequest(w http.ResponseWriter, r *http.Request, what string) (req updateDownloadRequest, ok bool) {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil && err != io.EOF {
		writeBadRequest(w, "invalid update "+what+" request: "+err.Error())
		return req, false
	}
	return req, s.isRunningVersion(w, req.CurrentVersion)
}

// isRunningVersion refuses a request that takes this for another version.
func (s *Server) isRunningVersion(w http.ResponseWriter, supplied string) bool {
	supplied = strings.TrimSpace(supplied)
	if supplied != "" && !strings.EqualFold(supplied, strings.TrimSpace(s.Cfg.BuildVersion)) {
		writeBadRequest(w, "current_version must match the running backend version")
		return false
	}
	return true
}

// latestUpdate looks for an update. If ok is false it has answered why it
// could not.
func (s *Server) latestUpdate(w http.ResponseWriter, r *http.Request, platform string) (result *updateCheckResult, ok bool) {
	result, err := s.resolveLatestUpdate(r.Context(), strings.TrimSpace(s.Cfg.BuildVersion), strings.TrimSpace(platform))
	switch {
	case err == nil:
		return result, true
	case errors.Is(err, errUpdatePlatformMismatch):
		writeError(w, http.StatusBadRequest, "update_platform_mismatch", err.Error())
	case errors.Is(err, errUpdatePlatformUnsupported):
		writeError(w, http.StatusBadRequest, "update_platform_unsupported", err.Error())
	default:
		writeError(w, http.StatusBadGateway, "update_check_failed", err.Error())
	}
	return nil, false
}

func (s *Server) handleUpdateCheck(w http.ResponseWriter, r *http.Request) {
	if !s.updateRequested(w, "update checks") || !s.isRunningVersion(w, r.URL.Query().Get("current_version")) {
		return
	}
	if result, ok := s.latestUpdate(w, r, r.URL.Query().Get("platform")); ok {
		writeJSON(w, http.StatusOK, result)
	}
}

func (s *Server) handleUpdateDownload(w http.ResponseWriter, r *http.Request) {
	if !s.updateRequested(w, "update downloads") {
		return
	}
	req, ok := s.readUpdateRequest(w, r, "download")
	if !ok {
		return
	}
	if staged, _, ok := s.stageLatestUpdate(w, r, req); ok {
		writeJSON(w, http.StatusOK, staged)
	}
}

// stageLatestUpdate downloads the update there is. If ok is false it has
// answered why it did not.
func (s *Server) stageLatestUpdate(w http.ResponseWriter, r *http.Request, req updateDownloadRequest) (staged map[string]any, result *updateCheckResult, ok bool) {
	if result, ok = s.latestUpdate(w, r, req.Platform); !ok {
		return nil, nil, false
	}
	if !result.UpdateAvailable {
		code := result.CompatibilityStatus
		if code == "not_newer" {
			code = "update_not_newer"
		}
		writeError(w, http.StatusConflict, code, result.CompatibilityReason)
		return nil, nil, false
	}
	if req.AssetName != "" && req.AssetName != result.SelectedAsset.Name {
		writeBadRequest(w, "requested update asset is not part of the latest release")
		return nil, nil, false
	}
	staged, err := s.downloadAndStageUpdateAsset(r.Context(), result.CurrentVersion, result.LatestVersion, *result.SelectedAsset)
	if err != nil {
		writeError(w, http.StatusBadGateway, "update_download_failed", err.Error())
		return nil, nil, false
	}
	return staged, result, true
}

func (s *Server) handleUpdateApply(w http.ResponseWriter, r *http.Request) {
	if !s.updateRequested(w, "updates") {
		return
	}
	if s.RequestShutdown == nil {
		writeError(w, http.StatusServiceUnavailable, "update_apply_unmanaged", "the backend was not started by an update-aware managed launcher")
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "update_ack_flush_unsupported", "the HTTP transport cannot flush the update acknowledgement")
		return
	}
	req, ok := s.readUpdateRequest(w, r, "apply")
	if !ok {
		return
	}
	if err := validateUpdateApplyHelper(s.updateStagingRoot()); err != nil {
		writeError(w, http.StatusServiceUnavailable, "update_apply_helper_invalid", err.Error())
		return
	}
	req.AssetName = ""
	staged, result, ok := s.stageLatestUpdate(w, r, req)
	if !ok {
		return
	}
	staged["status"] = "accepted"
	staged["policy_version"] = "update-apply.v1"
	staged["runtime_os"] = result.RuntimeOS
	staged["runtime_arch"] = result.RuntimeArch
	staged["distribution"] = result.Distribution
	staged["platform"] = result.Platform
	staged["apply_timing"] = "after_backend_exit"
	staged["shutdown_requested"] = true
	staged["exit_code"] = UpdateApplyExitCode
	staged["next_step"] = "managed_launcher_apply_pending_update"
	writeJSON(w, http.StatusOK, staged)
	flusher.Flush()
	s.RequestShutdown(UpdateApplyExitCode)
}

func (s *Server) resolveLatestUpdate(ctx context.Context, currentVersion, platform string) (*updateCheckResult, error) {
	repo := strings.TrimSpace(s.Cfg.UpdateGitHubRepo)
	if !isSafeGitHubRepo(repo) {
		return nil, fmt.Errorf("invalid update repository %q", repo)
	}
	platform, err := authoritativeUpdatePlatform(platform, runtime.GOOS, runtime.GOARCH)
	if err != nil {
		return nil, err
	}
	release, err := fetchGitHubLatestRelease(ctx, repo)
	if err != nil {
		return nil, err
	}
	latest := versionFromTag(release.TagName)
	selected := selectUpdateAsset(platform, release.Assets)
	result := &updateCheckResult{
		Status:              "ok",
		PolicyVersion:       "update-check.v2",
		Repository:          repo,
		Channel:             strings.TrimSpace(s.Cfg.UpdateChannel),
		CurrentVersion:      strings.TrimSpace(currentVersion),
		LatestVersion:       latest,
		UpdateAvailable:     false,
		Platform:            platform,
		RuntimeOS:           runtime.GOOS,
		RuntimeArch:         runtime.GOARCH,
		Distribution:        detectRuntimeDistribution(runtime.GOOS, "/etc/os-release"),
		SelectedAsset:       selected,
		ApplySupported:      s.updateApplySupported(),
		DownloadSupported:   selected != nil,
		ReleaseTag:          release.TagName,
		ReleaseName:         release.Name,
		ReleaseURL:          release.HTMLURL,
		ReleasePrerelease:   release.Prerelease,
		ReleasePublishedAt:  release.PublishedAt,
		CompatibilityStatus: "not_newer",
	}
	if compareVersions(latest, currentVersion) <= 0 {
		result.CompatibilityReason = "the latest release is not newer than the running backend"
		return result, nil
	}
	if s.RequestShutdown == nil {
		result.CompatibilityStatus = "managed_launcher_unavailable"
		result.CompatibilityReason = "the backend was not started by an update-aware managed launcher"
		return result, nil
	}
	if selected == nil {
		result.CompatibleAssetNote = "no asset name matched the requested platform"
		result.CompatibilityStatus = "platform_asset_missing"
		result.CompatibilityReason = "the release does not contain a package for the running OS and CPU"
		return result, nil
	}
	root := s.updateStagingRoot()
	if err := validateUpdateApplyHelper(root); err != nil {
		result.CompatibilityStatus = "apply_helper_unavailable"
		result.CompatibilityReason = err.Error()
		return result, nil
	}
	if err := s.preflightUpdateAsset(ctx, filepath.Dir(root), strings.TrimSpace(currentVersion), latest, *selected); err != nil {
		result.CompatibilityStatus = updateCompatibilityStatus(err)
		result.CompatibilityReason = err.Error()
		return result, nil
	}
	result.UpdateAvailable = true
	result.CompatibilityStatus = "compatible"
	result.CompatibilityReason = "candidate package passed direct-update preflight"
	return result, nil
}

func updateCompatibilityStatus(err error) string {
	var updateErr *packageupdate.UpdateError
	if errors.As(err, &updateErr) && strings.TrimSpace(updateErr.Code) != "" {
		return "preflight_" + strings.TrimSpace(updateErr.Code)
	}
	return "preflight_failed"
}

// getForUpdate opens an HTTPS address. what names it in an error.
func getForUpdate(ctx context.Context, what, address string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSpace(address), nil)
	if err != nil || req.URL.Scheme != "https" || req.URL.Hostname() == "" {
		return nil, fmt.Errorf("%s needs an HTTPS address", what)
	}
	req.Header.Set("Accept", "application/vnd.github+json, */*")
	req.Header.Set("User-Agent", "Archive-Center-Updater")
	resp, err := updateHTTPClient.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		defer resp.Body.Close()
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("%s returned %d: %s", what, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return resp, nil
}

func fetchGitHubLatestRelease(ctx context.Context, repo string) (*githubReleaseResponse, error) {
	resp, err := getForUpdate(ctx, "github latest release", "https://api.github.com/repos/"+repo+"/releases/latest")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var release githubReleaseResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&release); err != nil {
		return nil, err
	}
	if strings.TrimSpace(release.TagName) == "" {
		return nil, fmt.Errorf("github latest release response had no tag_name")
	}
	return &release, nil
}

func selectUpdateAsset(platform string, assets []githubAssetRecord) *updateAssetInfo {
	for _, preferUpdatePayload := range []bool{true, false} {
		for _, asset := range assets {
			if !strings.HasSuffix(strings.ToLower(asset.Name), ".zip") {
				continue
			}
			if !assetMatchesPlatform(asset.Name, platform) {
				continue
			}
			isUpdatePayload := strings.Contains(comparableAssetName(asset.Name), "update package")
			if isUpdatePayload != preferUpdatePayload {
				continue
			}
			return &updateAssetInfo{
				Name:        asset.Name,
				Size:        asset.Size,
				DownloadURL: asset.BrowserDownloadURL,
			}
		}
	}
	return nil
}

func assetMatchesPlatform(name, platform string) bool {
	comparable := comparableAssetName(name)
	switch platform {
	case "windows-x64":
		return strings.Contains(comparable, "windows") &&
			!strings.Contains(comparable, "windows arm64") &&
			!strings.Contains(comparable, "windows aarch64") &&
			strings.Contains(comparable, "package zip")
	case "windows-arm64":
		return strings.Contains(comparable, "windows arm64") && strings.Contains(comparable, "package zip")
	case "linux-x64":
		return strings.Contains(comparable, "linux x64")
	case "linux-arm64":
		return strings.Contains(comparable, "linux arm64")
	case "macos-intel":
		return strings.Contains(comparable, "macos intel")
	case "macos-apple-silicon":
		return strings.Contains(comparable, "macos apple silicon")
	case "termux-arm64":
		return strings.Contains(comparable, "termux arm64")
	}
	return false
}

func comparableAssetName(name string) string {
	lower := strings.ToLower(strings.TrimSpace(name))
	normalized := keptPattern(`[^a-z0-9]+`).ReplaceAllString(lower, " ")
	return strings.Join(strings.Fields(normalized), " ")
}

func (s *Server) downloadAndStageUpdateAsset(ctx context.Context, currentVersion, latestVersion string, asset updateAssetInfo) (map[string]any, error) {
	root := s.updateStagingRoot()
	targetDir := filepath.Join(root, cmp.Or(sanitizePathSegment(latestVersion), "latest"))
	target, n, err := s.downloadUpdateAsset(ctx, asset, targetDir)
	if err != nil {
		return nil, err
	}
	applySupported := validateUpdateApplyHelper(root) == nil
	pendingPath := ""
	if applySupported {
		pendingPath = filepath.Join(root, "pending-update.json")
		pending, _ := json.MarshalIndent(pendingPackageUpdate{
			ContractVersion: "archive-center.pending-update.v1",
			CurrentVersion:  currentVersion,
			TargetVersion:   latestVersion,
			AssetPath:       target,
			RequiredFiles:   requiredUpdatePackageFiles(runtime.GOOS),
		}, "", "  ")
		if err := writeDataFileAtomic(pendingPath, append(pending, '\n')); err != nil {
			return nil, err
		}
	}
	return map[string]any{
		"status":            "ok",
		"policy_version":    "update-download.v1",
		"latest_version":    latestVersion,
		"asset_name":        asset.Name,
		"bytes":             n,
		"staged_path":       target,
		"apply_supported":   applySupported,
		"apply_timing":      "next_start",
		"pending_path":      pendingPath,
		"next_step":         map[bool]string{true: "restart_archive_center_to_apply", false: "manual_apply_or_install_updater_helper"}[applySupported],
		"staging_directory": targetDir,
	}, nil
}

func (s *Server) preflightUpdateAsset(ctx context.Context, packageRoot, currentVersion, targetVersion string, asset updateAssetInfo) error {
	dir, err := os.MkdirTemp("", "archive-center-update-check-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	target, _, err := s.downloadUpdateAsset(ctx, asset, dir)
	if err != nil {
		return err
	}
	return packageupdate.PreflightCandidate(packageRoot, packageupdate.Candidate{
		CurrentVersion: currentVersion,
		TargetVersion:  targetVersion,
		AssetPath:      target,
		RequiredFiles:  requiredUpdatePackageFiles(runtime.GOOS),
	})
}

// downloadUpdateAsset saves the package in dir. A download that fails leaves
// no file, and the one of an earlier download as it was.
func (s *Server) downloadUpdateAsset(ctx context.Context, asset updateAssetInfo, dir string) (target string, size int64, err error) {
	name := sanitizeAssetFileName(asset.Name)
	if name == "" {
		return "", 0, errors.New("invalid update asset filename")
	}
	resp, err := getForUpdate(ctx, "asset download", asset.DownloadURL)
	if err != nil {
		return "", 0, err
	}
	defer resp.Body.Close()
	limit := s.Cfg.UpdateMaxDownloadBytes
	if limit <= 0 {
		limit = 1024 * 1024 * 1024
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", 0, err
	}
	target = filepath.Join(dir, name)
	out, err := os.Create(target + ".tmp")
	if err != nil {
		return "", 0, err
	}
	size, err = io.Copy(out, io.LimitReader(resp.Body, limit+1))
	err = errors.Join(err, out.Close())
	if err == nil && size > limit {
		err = errors.New("download exceeded configured limit")
	}
	if err == nil {
		err = os.Rename(out.Name(), target)
	}
	if err != nil {
		_ = os.Remove(out.Name())
		return "", 0, err
	}
	return target, size, nil
}

func requiredUpdatePackageFiles(goos string) []string {
	posix := func(starter string) []string {
		return []string{
			"bin/archive-center-go",
			"bin/archive-center-updater",
			"bin/mariadb-schema",
			packageupdate.PackageReleaseStatusName,
			"scripts/start-full-posix.sh",
			starter,
			"Archive Center.js",
		}
	}
	switch strings.ToLower(strings.TrimSpace(goos)) {
	case "windows":
		return []string{
			"bin/archive-center-go.exe",
			"bin/archive-center-updater.exe",
			"bin/mariadb-schema.exe",
			packageupdate.PackageReleaseStatusName,
			"scripts/start-full-windows.ps1",
			"01_start_archive_center_windows.bat",
			"Archive Center.js",
		}
	case "darwin":
		return posix("scripts/start-full-macos.sh")
	case "android":
		return posix("scripts/install-and-start-termux.sh")
	}
	return posix("scripts/start-full-linux.sh")
}

func (s *Server) updateStagingRoot() string {
	root := cmp.Or(strings.TrimSpace(s.Cfg.UpdateStagingDir), ".updates")
	if full, err := filepath.Abs(root); err == nil {
		root = full
	}
	return root
}

func (s *Server) updateApplySupported() bool {
	return s.RequestShutdown != nil && validateUpdateApplyHelper(s.updateStagingRoot()) == nil
}

func validateUpdateApplyHelper(stagingRoot string) error {
	if !strings.EqualFold(filepath.Base(stagingRoot), ".updates") {
		return fmt.Errorf("update staging directory must be the package .updates directory")
	}
	if err := packageupdate.ValidateInstalledApplyHelper(filepath.Dir(stagingRoot)); err != nil {
		return fmt.Errorf("installed update helper validation failed: %w", err)
	}
	return nil
}

func isSafeGitHubRepo(repo string) bool {
	return keptPattern(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`).MatchString(strings.TrimSpace(repo))
}

func detectUpdatePlatform(goos, goarch string) string {
	switch goos + "/" + goarch {
	case "windows/amd64":
		return "windows-x64"
	case "windows/arm64":
		return "windows-arm64"
	case "linux/amd64":
		return "linux-x64"
	case "linux/arm64":
		return "linux-arm64"
	case "darwin/amd64":
		return "macos-intel"
	case "darwin/arm64":
		return "macos-apple-silicon"
	case "android/arm64":
		return "termux-arm64"
	default:
		return goos + "-" + goarch
	}
}

func authoritativeUpdatePlatform(supplied, goos, goarch string) (string, error) {
	detected := detectUpdatePlatform(strings.ToLower(strings.TrimSpace(goos)), strings.ToLower(strings.TrimSpace(goarch)))
	if !isSupportedUpdatePlatform(detected) {
		return "", fmt.Errorf("%w: runtime %s/%s", errUpdatePlatformUnsupported, goos, goarch)
	}
	if strings.TrimSpace(supplied) == "" {
		return detected, nil
	}
	requested := normalizeUpdatePlatform(supplied)
	if !isSupportedUpdatePlatform(requested) {
		return "", fmt.Errorf("%w: %s", errUpdatePlatformUnsupported, supplied)
	}
	if requested != detected {
		return "", fmt.Errorf("%w: requested %s, runtime %s", errUpdatePlatformMismatch, requested, detected)
	}
	return detected, nil
}

func isSupportedUpdatePlatform(platform string) bool {
	switch platform {
	case "windows-x64", "windows-arm64", "linux-x64", "linux-arm64", "macos-intel", "macos-apple-silicon", "termux-arm64":
		return true
	}
	return false
}

func detectRuntimeDistribution(goos, osRelease string) string {
	if goos != "linux" {
		return ""
	}
	data, _ := os.ReadFile(osRelease) // Without it the distribution is unknown.
	return parseOSReleaseDistribution(string(data))
}

func parseOSReleaseDistribution(data string) string {
	for _, line := range strings.Split(data, "\n") {
		key, value, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok || key != "ID" {
			continue
		}
		value = strings.TrimSpace(value)
		if unquoted, unquoteErr := strconv.Unquote(value); unquoteErr == nil {
			value = unquoted
		}
		return strings.ToLower(strings.TrimSpace(value))
	}
	return ""
}

func normalizeUpdatePlatform(platform string) string {
	p := strings.ToLower(strings.TrimSpace(platform))
	p = strings.ReplaceAll(p, "_", "-")
	switch p {
	case "", "windows", "win", "win32", "win64", "windows-amd64", "windows-x86-64":
		return "windows-x64"
	case "windows-aarch64":
		return "windows-arm64"
	case "linux", "linux-amd64", "linux-x86-64":
		return "linux-x64"
	case "linux-aarch64":
		return "linux-arm64"
	case "darwin-amd64", "macos-amd64", "macos-x64":
		return "macos-intel"
	case "darwin-arm64", "macos-arm64", "macos-silicon":
		return "macos-apple-silicon"
	case "android-arm64", "termux", "termux-aarch64":
		return "termux-arm64"
	default:
		return p
	}
}

func versionFromTag(tag string) string {
	v := strings.TrimSpace(tag)
	v = strings.TrimPrefix(v, "refs/tags/")
	v = strings.TrimPrefix(strings.TrimPrefix(v, "v"), "V")
	return v
}

func compareVersions(a, b string) int {
	ap, apre := parseVersion(a)
	bp, bpre := parseVersion(b)
	if order := slices.Compare(ap[:], bp[:]); order != 0 || apre == bpre {
		return order
	}
	// The final version comes after all of its prereleases.
	if apre == "" {
		return 1
	}
	if bpre == "" {
		return -1
	}
	return comparePrerelease(apre, bpre)
}

func parseVersion(version string) ([3]int, string) {
	clean := versionFromTag(version)
	pre := ""
	if idx := strings.IndexAny(clean, "-+ "); idx >= 0 {
		if clean[idx] == '-' {
			pre = strings.TrimSpace(clean[idx+1:])
			if plus := strings.Index(pre, "+"); plus >= 0 {
				pre = pre[:plus]
			}
		}
		clean = clean[:idx]
	}
	parts := strings.Split(clean, ".")
	var out [3]int
	for i := range min(len(parts), len(out)) {
		out[i], _ = strconv.Atoi(keptPattern(`[^0-9]`).ReplaceAllString(parts[i], ""))
	}
	return out, strings.ToLower(pre)
}

// comparePrerelease compares the parts one by one: numbers by value and before
// words, words by letters, and fewer parts before more.
func comparePrerelease(a, b string) int {
	return slices.CompareFunc(prereleaseParts(a), prereleaseParts(b), func(left, right string) int {
		ln, lerr := strconv.Atoi(left)
		rn, rerr := strconv.Atoi(right)
		switch {
		case lerr == nil && rerr == nil:
			return cmp.Compare(ln, rn)
		case lerr == nil:
			return -1
		case rerr == nil:
			return 1
		}
		return cmp.Compare(left, right)
	})
}

func prereleaseParts(value string) []string {
	value = keptPattern(`([A-Za-z]+)([0-9]+)`).ReplaceAllString(value, `$1.$2`)
	return strings.FieldsFunc(value, func(r rune) bool { return r == '.' || r == '-' || r == '_' })
}

// sanitizeAssetFileName is the last part of a name; "" if that is no file.
func sanitizeAssetFileName(name string) string {
	base := path.Base(strings.ReplaceAll(strings.TrimSpace(name), "\\", "/"))
	base = strings.ReplaceAll(base, "\x00", "")
	if base == "." || base == ".." || base == "/" {
		return ""
	}
	return base
}

func sanitizePathSegment(value string) string {
	s := keptPattern(`[^A-Za-z0-9_.-]+`).ReplaceAllString(strings.TrimSpace(value), "_")
	return strings.Trim(s, "._-")
}
