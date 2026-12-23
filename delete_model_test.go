package main

import (
	"os"
	"path/filepath"
	"testing"
)

func deleteTestApp(t *testing.T, names ...string) (*App, string) {
	t.Helper()
	dir := t.TempDir()
	models := filepath.Join(dir, "models")
	if err := os.MkdirAll(models, 0755); err != nil {
		t.Fatal(err)
	}
	for _, n := range names {
		if err := os.WriteFile(filepath.Join(models, n), []byte("x"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	a := &App{basaltDir: dir, modelsDir: models, stateFile: filepath.Join(dir, "s.json")}
	a.ScanLocalModels()
	return a, models
}

func TestDeleteModel(t *testing.T) {
	a, dir := deleteTestApp(t, "a.basalt", "b.basalt")
	a.state.FitOverrides = map[string]map[string]interface{}{"a.basalt": {"expert-cache": 1}, "b.basalt": {"expert-cache": 2}}
	a.state.Measurements = map[string]Measurement{"a.basalt": {}, "b.basalt": {}}
	if err := a.DeleteModel(filepath.Join(dir, "a.basalt")); err != nil {
		t.Fatal(err)
	}
	if fileExists(filepath.Join(dir, "a.basalt")) || !fileExists(filepath.Join(dir, "b.basalt")) {
		t.Error("exactly a.basalt must be gone")
	}
	if len(a.localModels) != 1 || len(a.state.FitOverrides) != 1 || len(a.state.Measurements) != 1 {
		t.Errorf("left: %v %v %v", a.localModels, a.state.FitOverrides, a.state.Measurements)
	}
}

func TestDeleteModelAllParts(t *testing.T) {
	a, dir := deleteTestApp(t, "big-01.basalt", "big-02.basalt", "bigger-01.basalt")
	if err := a.DeleteModel(filepath.Join(dir, "big-01.basalt")); err != nil {
		t.Fatal(err)
	}
	if fileExists(filepath.Join(dir, "big-01.basalt")) || fileExists(filepath.Join(dir, "big-02.basalt")) || !fileExists(filepath.Join(dir, "bigger-01.basalt")) {
		t.Error("both parts of big must be gone, bigger must stay")
	}
}

func TestDeleteModelRefuses(t *testing.T) {
	a, dir := deleteTestApp(t, "a.basalt")
	outside := filepath.Join(filepath.Dir(dir), "x.basalt")
	if err := os.WriteFile(outside, []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{outside, filepath.Join(dir, "..", "x.basalt"), filepath.Join(dir, "missing.basalt"), dir, ""} {
		if a.DeleteModel(p) == nil {
			t.Errorf("%q must be refused", p)
		}
	}
	a.tuneCancel = func() {}
	if a.DeleteModel(filepath.Join(dir, "a.basalt")) == nil {
		t.Error("not during a test run")
	}
	if !fileExists(outside) || !fileExists(filepath.Join(dir, "a.basalt")) {
		t.Error("nothing may be deleted")
	}
}

func TestDeleteModelInUseKeepsAllParts(t *testing.T) {
	a, dir := deleteTestApp(t, "big-01.basalt", "big-02.basalt")
	f, err := os.Open(filepath.Join(dir, "big-02.basalt")) // Go opens without FILE_SHARE_DELETE
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if a.DeleteModel(filepath.Join(dir, "big-01.basalt")) == nil {
		t.Fatal("a file in use must not be deleted")
	}
	if !fileExists(filepath.Join(dir, "big-01.basalt")) || !fileExists(filepath.Join(dir, "big-02.basalt")) {
		t.Error("both parts must still be there")
	}
}
