package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// modelFiles lists the files of an installed model: one, or every part of a
// multi-part pack.
func modelFiles(path string) ([]string, error) {
	base, _, multi := parseMultiPartBasalt(filepath.Base(path))
	if !multi {
		return []string{path}, nil
	}
	dir := filepath.Dir(path)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var files []string
	for _, e := range entries {
		if b, _, ok := parseMultiPartBasalt(e.Name()); ok && b == base && !e.IsDir() {
			files = append(files, filepath.Join(dir, e.Name()))
		}
	}
	return files, nil
}

// removeModelFiles deletes all files or none: a rename fails while a program
// has the file open, and then the parts renamed before get their names back.
func removeModelFiles(files []string) error {
	const mark = ".deleting"
	for i, f := range files {
		if err := os.Rename(f, f+mark); err != nil {
			for _, done := range files[:i] {
				_ = os.Rename(done+mark, done)
			}
			return err
		}
	}
	var first error
	for _, f := range files {
		if err := os.Remove(f + mark); err != nil {
			_ = os.Rename(f+mark, f)
			if first == nil {
				first = err
			}
		}
	}
	return first
}

// DeleteModel permanently deletes a model from the models folder, with what the
// manager learned and measured for it. The interface asks the user first.
func (a *App) DeleteModel(path string) error {
	clean := filepath.Clean(path)
	a.mu.RLock()
	modelsDir := filepath.Clean(a.modelsDir)
	var m *LocalModel
	for i := range a.localModels {
		if strings.EqualFold(filepath.Clean(a.localModels[i].Path), clean) {
			cp := a.localModels[i]
			m = &cp
			break
		}
	}
	a.mu.RUnlock()
	if m == nil || !strings.EqualFold(filepath.Dir(clean), modelsDir) || !strings.EqualFold(filepath.Ext(clean), ".basalt") {
		return errors.New(tr("Only models in the models folder can be deleted.", "Es können nur Modelle aus dem Modellordner gelöscht werden."))
	}
	if a.tuning() {
		return errors.New(tr("A test run is in progress. Cancel it first.", "Es läuft gerade ein Testlauf. Brich ihn zuerst ab."))
	}
	a.procMu.Lock()
	running := a.serverCmd != nil
	a.procMu.Unlock()
	if running {
		a.fitMu.Lock()
		inUse := false
		for _, f := range a.activeFit {
			inUse = inUse || strings.EqualFold(f.FileName, m.FileName)
		}
		a.fitMu.Unlock()
		if inUse {
			return errors.New(tr("This model is running. Stop it first.", "Dieses Modell läuft gerade. Stoppe es zuerst."))
		}
	}

	files, err := modelFiles(clean)
	if err != nil {
		return err
	}
	if err := removeModelFiles(files); err != nil {
		a.emitLog(fmt.Sprintf(tr("[manager] Could not delete %s: %v", "[manager] %s konnte nicht gelöscht werden: %v"), m.FileName, err), "err")
		a.ReloadLocalModels()
		return errors.New(tr("The model could not be deleted. Another program may still be using it.", "Das Modell ließ sich nicht löschen. Vielleicht benutzt es noch ein anderes Programm."))
	}
	a.mu.Lock()
	delete(a.state.FitOverrides, m.FileName)
	delete(a.state.ProbeOverrides, m.FileName)
	delete(a.state.Measurements, m.FileName)
	a.mu.Unlock()
	a.saveState()
	a.emitLog(fmt.Sprintf(tr("[manager] Deleted %s (%.1f GB freed).", "[manager] %s gelöscht (%.1f GB frei geworden)."), m.FileName, m.SizeGB), "ok")
	a.ReloadLocalModels()
	return nil
}
