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
