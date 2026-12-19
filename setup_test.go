package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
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
