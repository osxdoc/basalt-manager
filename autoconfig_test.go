package main

import (
	"path/filepath"
	"testing"
)

func TestAutoFormPerModel(t *testing.T) {
	qw, ms := qwenModel(t.TempDir()), mistralModel(t.TempDir())
	app, tmp := fitTestApp(t, qw, ms)
	app.stateFile = filepath.Join(tmp, "manager_state.json")
	app.hwInfo.RAMTotalGB = 61
	ms.SizeGB = 59.2
	app.localModels[1].SizeGB = 59.2

	f := app.autoForm(ServerConfigForm{Preset: autoPreset, SelectedModelPaths: []string{qw.Path}})
	if f.MaxContext != 262144 || f.Slots != 4 || f.CacheRAMMiB != 8192 || f.VRAMReserveMiB != 768 {
		t.Errorf("qwen defaults: ctx=%d slots=%d cache=%d reserve=%d", f.MaxContext, f.Slots, f.CacheRAMMiB, f.VRAMReserveMiB)
	}
	f = app.autoForm(ServerConfigForm{Preset: autoPreset, SelectedModelPaths: []string{ms.Path}})
	if f.Slots != 1 {
		t.Errorf("a model that fills the RAM gets one conversation, got %d", f.Slots)
	}
	// the user's choice and pins win
	f = app.autoForm(ServerConfigForm{Preset: autoPreset, SelectedModelPaths: []string{qw.Path}, Pins: []string{"vramReserveMib"}, VRAMReserveMiB: 1500,
		ModelOverrides: map[string]ModelOverride{qw.FileName: {MaxContext: 65536, Slots: 2, Vision: "off"}}})
	if f.MaxContext != 65536 || f.Slots != 2 || f.Vision != "off" || f.VRAMReserveMiB != 1500 {
		t.Errorf("choice lost: %+v", f.ModelOverrides)
	}
	// other presets are left alone
	if g := app.autoForm(ServerConfigForm{Preset: "light", MaxContext: 1234, SelectedModelPaths: []string{qw.Path}}); g.MaxContext != 1234 {
		t.Error("only the auto preset is worked out")
	}
	app.localModels[0].SizeGB = 260
	f = app.autoForm(ServerConfigForm{Preset: autoPreset, SelectedModelPaths: []string{qw.Path}})
	if f.PLE != "direct" || f.CacheRAMMiB != 0 || f.Slots != 1 {
		t.Errorf("model larger than RAM: ple=%s cache=%d slots=%d", f.PLE, f.CacheRAMMiB, f.Slots)
	}
	if info := app.GetAutoInfo(f); info.Error != "" || len(info.Items) == 0 || !info.LargerThanRAM {
		t.Errorf("auto info: %+v", info)
	}
}
