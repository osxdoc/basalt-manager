package main

import (
	"os/exec"
	"path/filepath"
	"testing"
)

const qwenRefusal = "[server] error: Qwen4-35B-A3B-NVFP4 did not load: --kv-pool full (4x262144) needs 12104 MiB of KV, 9650 MiB available; limit is --kv-pool 831200"

func TestKVFloorTokensAndRefusal(t *testing.T) {
	for _, c := range []struct {
		v    interface{}
		want int
	}{{"full", 4 * 262144}, {300000, 300000}, {"300k", 300000}, {"1M", 1000000}} {
		if got := kvFloorTokens(c.v, 262144, 4); got != c.want {
			t.Errorf("%v: got %d want %d", c.v, got, c.want)
		}
	}
	if l, ok := parseKVFloorRefusal(qwenRefusal); !ok || l != 831200 {
		t.Errorf("got %d %v", l, ok)
	}
	if _, ok := parseKVFloorRefusal("[server] kv       0.1GiB cuda0 slots=4x262144"); ok {
		t.Error("ordinary KV line must not match")
	}
}

func TestKVLimitDropsOnlyFloorsThatDoNotFit(t *testing.T) {
	qw := qwenModel(t.TempDir())
	app, tmp := fitTestApp(t, qw)
	app.stateFile = filepath.Join(tmp, "manager_state.json")
	cmd := &exec.Cmd{}
	app.serverCmd = cmd
	app.activeFit = []activeFitModel{{FileName: "other", Arch: "x", Alias: "Other"}, {FileName: qw.FileName, Arch: qw.Arch, Alias: "Qwen4-35B-A3B-NVFP4"}}
	app.fitRestarts = fitMaxAutoRestarts // no restart in the test
	app.handleServerLine(cmd, qwenRefusal)
	if l, ok := fitKVLimitFor(app.state.FitOverrides, qw.FileName); !ok || l != 831200 {
		t.Fatalf("limit not learned: %d %v", l, ok)
	}
	for _, c := range []struct {
		pool  string
		slots int
		want  interface{}
	}{{"full", 4, nil}, {"full", 1, "full"}, {"300k", 4, "300k"}, {"1M", 4, nil}} {
		cfg, err := app.buildConfigMap(ServerConfigForm{SelectedModelPaths: []string{qw.Path}, GPU: "0", MaxContext: 262144, Slots: c.slots, KVPool: c.pool}, filepath.Join(tmp, "c.json"))
		if err != nil {
			t.Fatal(err)
		}
		if got := cfg["models"].([]map[string]interface{})[0]["kv-pool"]; got != c.want {
			t.Errorf("kv-pool=%s slots=%d: got %v want %v", c.pool, c.slots, got, c.want)
		}
	}
}

func musePlanModel(int8Starts, nvfp4Starts int) LocalModel {
	m := LocalModel{
		Path: `C:\m\Muse-Glimmer-1.5-30B-STQ.basalt`, FileName: "Muse-Glimmer-1.5-30B-STQ.basalt",
		Arch: "museglimmer", ModelName: "Muse-Glimmer-1.5-30B", SupportedKV: []string{"fp16", "fp8", "int8", "nvfp4"},
		PlanSummary: &ModelPlanSummary{LargestContext: map[string]ContextLimitInfo{"int8": {Starts: int8Starts}, "nvfp4": {Starts: nvfp4Starts}}},
	}
	m.ComputeCapabilities()
	return m
}

func TestTightCardNeverGetsTheLargerKV(t *testing.T) {
	for _, c := range []struct {
		int8, nvfp4 int
		req, want   string
	}{
		{300000, 500000, "auto", "int8"},
		{232448, 395264, "auto", "nvfp4"},
		{147456, 258048, "auto", "nvfp4"}, // both too small by the plan
		{147456, 258048, "int8", "int8"},  // the user's own choice
	} {
		m := musePlanModel(c.int8, c.nvfp4)
		if kv, _ := m.BestKVForContext(c.req, false, 262144); kv != c.want {
			t.Errorf("%+v: got %s", c, kv)
		}
	}
}

func TestRefusedContextSwitchesToCompactKV(t *testing.T) {
	const line = "[server] error: Muse-Glimmer-1.5-30B-STQ did not load: --max-context 262144 needs 3951 MiB, 3514 MiB available; lower --max-context"
	for _, pinned := range []bool{false, true} {
		m := musePlanModel(300000, 500000) // the plan was too optimistic
		app, _ := fitTestApp(t, m)
		app.stateFile = filepath.Join(t.TempDir(), "s.json")
		cmd := &exec.Cmd{}
		app.serverCmd = cmd
		app.fitRestarts = fitMaxAutoRestarts // no restart in the test
		app.activeFit = []activeFitModel{{FileName: m.FileName, Arch: m.Arch, Alias: m.Alias, KV: "int8"}}
		form := ServerConfigForm{Preset: autoPreset, KV: "auto", SelectedModelPaths: []string{m.Path}, ModelOverrides: map[string]ModelOverride{m.FileName: {MaxContext: 262144, Slots: 1}}}
		if pinned {
			form.KV, form.Pins = "int8", []string{"kv"}
		}
		app.lastStartForm = &form
		app.handleServerLine(cmd, line)
		kv := kvTypeFor(app.localModels[0], app.autoForm(form))
		if pinned && (app.fitHandled || kv != "int8") {
			t.Errorf("a format the user fixed must stay, got %s", kv)
		}
		if !pinned && (!app.fitHandled || kv != "nvfp4") {
			t.Errorf("expected nvfp4 after the refusal, got %s", kv)
		}
		if kv, _ := app.localModels[0].BestKVForContext("auto", false, 131072); kv != "int8" {
			t.Errorf("a smaller context should still use int8, got %s", kv)
		}
	}
}
