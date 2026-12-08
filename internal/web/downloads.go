package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"sync"
	"time"
)

type releaseAssetSpec struct {
	Repo    string
	Pattern *regexp.Regexp
}

var downloadAssets = map[string]releaseAssetSpec{
	"singbox-mac":           {Repo: "SagerNet/sing-box", Pattern: regexp.MustCompile(`^SFM-[0-9][\w.-]*-Universal\.pkg$`)},
	"singbox-windows-x64":   {Repo: "SagerNet/sing-box", Pattern: regexp.MustCompile(`^SFW-[0-9][\w.-]*-x64\.exe$`)},
	"singbox-windows-arm64": {Repo: "SagerNet/sing-box", Pattern: regexp.MustCompile(`^SFW-[0-9][\w.-]*-arm64\.exe$`)},
	"v2rayn-mac-arm64":      {Repo: "2dust/v2rayN", Pattern: regexp.MustCompile(`^v2rayN-macos-arm64\.dmg$`)},
	"v2rayn-mac-x64":        {Repo: "2dust/v2rayN", Pattern: regexp.MustCompile(`^v2rayN-macos-64\.dmg$`)},
	"v2rayn-windows-x64":    {Repo: "2dust/v2rayN", Pattern: regexp.MustCompile(`^v2rayN-windows-64\.zip$`)},
	"v2rayn-windows-arm64":  {Repo: "2dust/v2rayN", Pattern: regexp.MustCompile(`^v2rayN-windows-arm64\.zip$`)},
	"karing-android-arm64":  {Repo: "KaringX/karing", Pattern: regexp.MustCompile(`^karing_[0-9.]+_android_arm64-v8a\.apk$`)},
	"karing-android-armv7":  {Repo: "KaringX/karing", Pattern: regexp.MustCompile(`^karing_[0-9.]+_android_armeabi-v7a\.apk$`)},
	"v2rayng-android-arm64": {Repo: "2dust/v2rayNG", Pattern: regexp.MustCompile(`^v2rayNG_[0-9.]+_arm64-v8a\.apk$`)},
	"v2rayng-android-armv7": {Repo: "2dust/v2rayNG", Pattern: regexp.MustCompile(`^v2rayNG_[0-9.]+_armeabi-v7a\.apk$`)},
}

var (
	releaseTagRe = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)
	dlCacheMu    sync.Mutex
	dlCache      = map[string]dlCacheEntry{}
)

type dlCacheEntry struct {
	expires time.Time
	url     string
}

func resolveDownloadURL(key string) (string, bool) {
	spec, ok := downloadAssets[key]
	if !ok {
		return "", false
	}
	fallback := fmt.Sprintf("https://github.com/%s/releases/latest", spec.Repo)
	dlCacheMu.Lock()
	if ent, hit := dlCache[key]; hit && time.Now().Before(ent.expires) {
		dlCacheMu.Unlock()
		return ent.url, true
	}
	dlCacheMu.Unlock()

	resolved := fallback
	req, err := http.NewRequest("GET", fmt.Sprintf("https://api.github.com/repos/%s/releases/latest", spec.Repo), nil)
	if err == nil {
		req.Header.Set("Accept", "application/vnd.github+json")
		req.Header.Set("User-Agent", "nodepanel-go")
		client := &http.Client{Timeout: 5 * time.Second}
		if resp, err := client.Do(req); err == nil {
			defer resp.Body.Close()
			var rel struct {
				TagName string `json:"tag_name"`
				Assets  []struct {
					Name  string `json:"name"`
					State string `json:"state"`
				} `json:"assets"`
			}
			if json.NewDecoder(resp.Body).Decode(&rel) == nil && releaseTagRe.MatchString(rel.TagName) {
				var matches []string
				for _, a := range rel.Assets {
					if a.State == "uploaded" && spec.Pattern.MatchString(a.Name) {
						matches = append(matches, a.Name)
					}
				}
				if len(matches) == 1 {
					resolved = fmt.Sprintf("https://github.com/%s/releases/download/%s/%s",
						spec.Repo, url.PathEscape(rel.TagName), url.PathEscape(matches[0]))
				}
			}
		}
	}

	dlCacheMu.Lock()
	dlCache[key] = dlCacheEntry{expires: time.Now().Add(time.Hour), url: resolved}
	dlCacheMu.Unlock()
	return resolved, true
}
