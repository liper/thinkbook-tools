//go:build windows

package app

import (
	"strings"
	"testing"

	"thinkbook-tools/internal/update"
)

func TestUpdateMenuText(t *testing.T) {
	a := &trayApp{}
	text, flags := a.updateMenuText()
	if text != "检查更新" || flags != mfString {
		t.Fatalf("idle menu = %q flags=%d", text, flags)
	}

	a.updateChecking = true
	text, flags = a.updateMenuText()
	if text != "正在检查更新..." || flags&(mfGrayed|mfDisabled) == 0 {
		t.Fatalf("checking menu = %q flags=%d", text, flags)
	}

	a.updateChecking = false
	a.updateRelease = update.Release{Tag: "v1.8.9", URL: "https://github.com/liper/thinkbook-tools/releases/tag/v1.8.9"}
	text, flags = a.updateMenuText()
	if !strings.Contains(text, "v1.8.9") || flags != mfString {
		t.Fatalf("available menu = %q flags=%d", text, flags)
	}
}

func TestIsValidReleaseURL(t *testing.T) {
	valid := "https://github.com/liper/thinkbook-tools/releases/tag/v1.8.9"
	if !isValidReleaseURL(valid) {
		t.Fatalf("GitHub release URL should be valid")
	}
	for _, raw := range []string{
		"http://github.com/liper/thinkbook-tools/releases/tag/v1.8.9",
		"https://evil.example.com/liper/thinkbook-tools/releases/tag/v1.8.9",
		"https://github.com.evil.example.com/x",
		"not a url",
		"",
	} {
		if isValidReleaseURL(raw) {
			t.Fatalf("URL should be rejected: %q", raw)
		}
	}
}
