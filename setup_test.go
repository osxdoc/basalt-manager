package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const doctorFresh = `{"schema":1,"ok":false,"checks":[{"id":"driver","status":"ok","message":"x"},{"id":"cublas","status":"fail","message":"cuBLAS 13 did not load"},{"id":"ram","status":"warn","message":"x"},{"id":"port","status":"fail","message":"in use"},{"id":"python","status":"fail","message":"Python (python) was not found"}]}`

func TestSetupIssues(t *testing.T) {
	var doc basaltDoctorOutput
	if err := json.Unmarshal([]byte(doctorFresh), &doc); err != nil {
		t.Fatal(err)
	}
	got := setupIssues(&doc, true)
	if len(got) != 2 || got[0].ID != "cublas" || got[1].Action != "python" {
		t.Fatalf("got %+v", got)
	}
	if got = setupIssues(&doc, false); got[1].Action != "" || got[1].Link == "" {
		t.Fatalf("without uv the manager cannot set up Python: %+v", got[1])
	}
}

func TestExplainFailureNamesTheMissingPiece(t *testing.T) {
	f := explainFailure([]string{
		"basalt doctor: error: cuBLAS 13 did not load (cublasLt64_13.dll is not beside the executable)",
		"basalt doctor: error: a problem above stops `basalt serve`",
	}, 1, 8080)
	if !strings.HasPrefix(f.Detail, "cuBLAS 13 did not load") {
		t.Fatalf("got %q", f.Detail)
	}
}

func TestUpdateKeepsCuBLASBesideTheExe(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	for p, text := range map[string]string{
		filepath.Join(src, "bin", "basalt.exe"):        "new",
		filepath.Join(dst, "bin", "basalt.exe"):        "old",
		filepath.Join(dst, "bin", "stale.exe"):         "old",
		filepath.Join(dst, "bin", "cublas64_13.dll"):   "dll",
		filepath.Join(dst, "bin", "cublasLt64_13.dll"): "dll",
	} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := applyBasaltReleaseTree(src, dst); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(dst, "bin", "basalt.exe")); string(b) != "new" {
		t.Error("basalt.exe was not replaced")
	}
	if fileExists(filepath.Join(dst, "bin", "stale.exe")) {
		t.Error("an old program file was left behind")
	}
	if !fileExists(filepath.Join(dst, "bin", "cublas64_13.dll")) || !fileExists(filepath.Join(dst, "bin", "cublasLt64_13.dll")) {
		t.Error("the update removed cuBLAS")
	}
}

func buildMockBasaltReleaseZip(t *testing.T, files map[string]string) ([]byte, string) {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range files {
		w, err := zw.Create("basalt-v0.10.0-windows-x64/" + name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	data := buf.Bytes()
	sum := sha256.Sum256(data)
	return data, hex.EncodeToString(sum[:])
}

func TestStandaloneExeOnboardingInstallFromEmptyDir(t *testing.T) {
	tmp := t.TempDir()
	app := &App{
		exeDir:    tmp,
		basaltDir: tmp,
		modelsDir: filepath.Join(tmp, "models"),
		stateFile: filepath.Join(tmp, "manager_state.json"),
	}

	// 1. Fresh standalone EXE state: no Basalt, no models, no catalog, no setup issues.
	bundle := app.GetInitialBundle()
	if bundle.HasBasalt {
		t.Fatal("expected HasBasalt=false in empty directory")
	}
	if len(bundle.LocalModels) != 0 || len(bundle.Catalog) != 0 {
		t.Fatalf("expected empty models and catalog, got models=%d catalog=%d", len(bundle.LocalModels), len(bundle.Catalog))
	}
	if issues := app.CheckSetup(); len(issues) != 0 {
		t.Fatalf("expected no setup issues before Basalt is installed, got %+v", issues)
	}

	// 2. Serve a mock GitHub release + zip + release.json manifest.
	catalogJSON := `{"models":[{"id":"Qwen4-35B-A3B","name":"Qwen4 35B A3B","type":"moe","maxContext":1048576,"input":["text"],"maxGpus":8,"expertsInRam":true,"pack":"https://huggingface.co/jesdga/Qwen4-35B-A3B-Basalt","guide":"qwen4-35b-a3b.md"}]}`
	zipBytes, zipSHA := buildMockBasaltReleaseZip(t, map[string]string{
		"bin/basalt.exe":                    "mock-basalt",
		"serve/server.py":                   "# mock serve",
		"docs/models/models.json":           catalogJSON,
		"data/flags.toml":                   "# flags",
		"data/profiles/qwen4exp-40x256.prof": "prof",
		"uv.lock":                           "version = 1\n",
		"pyproject.toml":                    "[project]\nname = \"basalt\"\n",
	})

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/releases/latest":
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"tag_name": "v0.10.0",
				"name":     "Basalt v0.10.0",
				"assets": []map[string]interface{}{
					{
						"name":                 "basalt-v0.10.0-windows-x64.zip",
						"size":                 len(zipBytes),
						"browser_download_url": srv.URL + "/basalt-v0.10.0-windows-x64.zip",
					},
					{
						"name":                 "release.json",
						"size":                 128,
						"browser_download_url": srv.URL + "/release.json",
					},
				},
			})
		case "/basalt-v0.10.0-windows-x64.zip":
			w.Header().Set("Content-Type", "application/zip")
			_, _ = w.Write(zipBytes)
		case "/release.json":
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"schema": 1,
				"assets": []map[string]string{
					{"name": "basalt-v0.10.0-windows-x64.zip", "sha256": zipSHA},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	origAPI := basaltGitHubLatestAPI
	basaltGitHubLatestAPI = srv.URL + "/releases/latest"
	t.Cleanup(func() { basaltGitHubLatestAPI = origAPI })

	// 3. Call StartBasaltUpdate() with latestRelease == nil to test auto-fetch.
	if err := app.StartBasaltUpdate(); err != nil {
		t.Fatalf("StartBasaltUpdate failed: %v", err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		app.updMu.Lock()
		active := app.updActive
		app.updMu.Unlock()
		if !active {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	app.updMu.Lock()
	stillActive := app.updActive
	app.updMu.Unlock()
	if stillActive {
		t.Fatal("install worker did not finish in time")
	}

	// 4. Verify extracted release tree and persisted state.
	for _, rel := range []string{
		filepath.Join("bin", "basalt.exe"),
		filepath.Join("serve", "server.py"),
		filepath.Join("docs", "models", "models.json"),
		filepath.Join("data", "flags.toml"),
		filepath.Join("data", "profiles", "qwen4exp-40x256.prof"),
		"uv.lock",
		"pyproject.toml",
		"manager_state.json",
	} {
		if !fileExists(filepath.Join(tmp, rel)) {
			t.Errorf("expected %s to exist after install", rel)
		}
	}

	after := app.GetInitialBundle()
	if !after.HasBasalt {
		t.Fatal("expected HasBasalt=true after install")
	}
	if len(after.Catalog) == 0 {
		t.Fatal("expected catalog loaded after install")
	}
}

func TestRealStandaloneOnboardingDoctorAndUVSync(t *testing.T) {
	realDir, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	if !fileExists(filepath.Join(realDir, "bin", "basalt.exe")) {
		t.Skip("bin/basalt.exe not present")
	}
	if findUVExe() == "" {
		t.Skip("uv not installed")
	}

	tmp := t.TempDir()
	if err := applyBasaltReleaseTree(realDir, tmp); err != nil {
		t.Fatalf("applyBasaltReleaseTree failed: %v", err)
	}

	app := &App{
		exeDir:    tmp,
		basaltDir: tmp,
		modelsDir: filepath.Join(tmp, "models"),
		stateFile: filepath.Join(tmp, "manager_state.json"),
	}
	if !fileExists(app.basaltExe()) {
		t.Fatal("expected copied basalt.exe")
	}
	if cat := app.LoadCatalog(); len(cat) == 0 {
		t.Fatal("expected catalog loaded from copied release tree")
	}

	issues := app.CheckSetup()
	foundPy := false
	for _, is := range issues {
		if is.ID == "python" {
			foundPy = true
			if is.Action != "python" {
				t.Errorf("expected python setup action to be 'python' when uv is available, got %+v", is)
			}
		}
	}
	if !foundPy {
		t.Logf("note: system Python on this machine already satisfies basalt doctor (%v); still testing uv sync --locked", issues)
	}

	if err := app.RunPipRequirements(); err != nil {
		t.Fatalf("RunPipRequirements failed: %v", err)
	}
	deadline := time.Now().Add(2 * time.Minute)
	for time.Now().Before(deadline) {
		app.procMu.Lock()
		running := app.auxCmd != nil
		app.procMu.Unlock()
		if !running {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	app.procMu.Lock()
	stillRunning := app.auxCmd != nil
	app.procMu.Unlock()
	if stillRunning {
		t.Fatal("uv sync did not finish in time")
	}

	if !fileExists(filepath.Join(tmp, ".venv", "Scripts", "python.exe")) {
		t.Fatal("expected .venv\\Scripts\\python.exe to be created by uv sync")
	}
	afterIssues := app.CheckSetup()
	for _, is := range afterIssues {
		if is.ID == "python" {
			t.Fatalf("expected python issue to be resolved after uv sync, still got %+v", is)
		}
	}
}
