package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckForManagerUpdates(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{
			"tag_name": "v9.9.9",
			"name": "Basalt Manager v9.9.9",
			"html_url": "https://github.com/osxdoc/basalt-manager/releases/tag/v9.9.9",
			"assets": [
				{"name": "Basalt-Manager.exe", "size": 14000000, "browser_download_url": "https://example.invalid/Basalt-Manager.exe"},
				{"name": "SHA256SUMS.txt", "size": 90, "browser_download_url": "https://example.invalid/SHA256SUMS.txt"}
			]
		}`))
	}))
	defer srv.Close()

	orig := managerGitHubLatestAPI
	managerGitHubLatestAPI = srv.URL
	defer func() { managerGitHubLatestAPI = orig }()

	a := &App{}
	info := a.CheckForManagerUpdates()
	if info.Error != "" {
		t.Fatalf("unexpected error: %s", info.Error)
	}
	if !info.IsNewer {
		t.Fatalf("expected v9.9.9 to be newer than %s", AppVersion)
	}
	if info.ExeAsset == nil || info.ExeAsset.Name != "Basalt-Manager.exe" {
		t.Fatalf("expected Basalt-Manager.exe asset, got %+v", info.ExeAsset)
	}
	if info.ChecksumsAsset == nil || info.ChecksumsAsset.Name != "SHA256SUMS.txt" {
		t.Fatalf("expected SHA256SUMS.txt asset, got %+v", info.ChecksumsAsset)
	}
}

func TestParseSHA256Sums(t *testing.T) {
	hash := strings.Repeat("a", 64)
	content := "# comment\n" + hash + "  Basalt-Manager.exe\n"
	got, err := parseSHA256Sums(content, "basalt-manager.exe")
	if err != nil || got != hash {
		t.Fatalf("got (%q, %v), want (%q, nil)", got, err, hash)
	}
	if _, err := parseSHA256Sums(content, "other.exe"); err == nil {
		t.Fatalf("expected error for missing file")
	}
}

func TestVerifyPEExecutableAndSwap(t *testing.T) {
	tmp := t.TempDir()
	bad := filepath.Join(tmp, "bad.exe")
	_ = os.WriteFile(bad, []byte("<html>not an exe</html>"), 0644)
	if err := verifyPEExecutable(bad); err == nil {
		t.Fatalf("expected small/non-PE file to fail verification")
	}

	good := filepath.Join(tmp, "Basalt-Manager.exe.new")
	payload := append([]byte{'M', 'Z'}, bytes.Repeat([]byte{0}, 1024*1024)...)
	if err := os.WriteFile(good, payload, 0755); err != nil {
		t.Fatal(err)
	}
	if err := verifyPEExecutable(good); err != nil {
		t.Fatalf("expected valid PE header and size to pass: %v", err)
	}

	cur := filepath.Join(tmp, "Basalt-Manager.exe")
	if err := os.WriteFile(cur, []byte("old-version"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := swapExecutableFiles(cur, good); err != nil {
		t.Fatalf("swapExecutableFiles failed: %v", err)
	}
	gotCur, err := os.ReadFile(cur)
	if err != nil || len(gotCur) != len(payload) {
		t.Fatalf("expected swapped executable at %s", cur)
	}
	gotOld, err := os.ReadFile(cur + ".old")
	if err != nil || string(gotOld) != "old-version" {
		t.Fatalf("expected previous executable moved to .old")
	}
}
