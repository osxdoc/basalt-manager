package main

import (
	"reflect"
	"strings"
	"testing"
)

func TestParseDoneLine(t *testing.T) {
	p, ok := parseDoneLine("[server] s1 done  pp=98824/10606c 5.1s 17285t/s  tg=57 264.7t/s acc=56% dl=2.2  ttft=5.2s  end=stop")
	if !ok || p.PromptTokens != 98824 || p.ReadTPS != 17285 || p.WriteTPS != 264.7 {
		t.Fatalf("got %+v %v", p, ok)
	}
	if _, ok := parseDoneLine("[server] s1 read  pp=98820/98824 17624t/s 5s"); ok {
		t.Error("a progress line is not a result")
	}
}

func TestTuneCandidates(t *testing.T) {
	if got := tuneCandidates(870, 0, 0, 29); !reflect.DeepEqual(got, []int{870, 0, 696, 1044}) {
		t.Errorf("learned: %v", got)
	}
	if got := tuneCandidates(0, 4516, 10240, 0); !reflect.DeepEqual(got, []int{0, 3839, 3161}) {
		t.Errorf("planned: %v", got)
	}
	if got := tuneCandidates(0, 100, 100, 0); !reflect.DeepEqual(got, []int{0}) {
		t.Errorf("all experts fit: %v", got)
	}
}

func TestPickVariant(t *testing.T) {
	pt := []TunePoint{{1000, 100, 10}}
	v := func(s float64) TuneVariant { return TuneVariant{Points: pt, Seconds: s} }
	bad := TuneVariant{Error: "x"}
	for _, c := range []struct {
		vs   []TuneVariant
		want int
	}{
		{[]TuneVariant{v(100), v(98)}, 0}, // within the noise
		{[]TuneVariant{v(100), v(80), v(90)}, 1},
		{[]TuneVariant{bad, v(90)}, 1},
		{[]TuneVariant{bad, bad}, -1},
	} {
		if got := pickVariant(c.vs); got != c.want {
			t.Errorf("got %d want %d", got, c.want)
		}
	}
}

func TestConfirmsWin(t *testing.T) {
	pt := []TunePoint{{1000, 100, 10}}
	v := func(s float64) TuneVariant { return TuneVariant{Points: pt, Seconds: s} }
	if !confirmsWin(v(160), v(110)) || confirmsWin(v(160), v(217)) || confirmsWin(v(160), v(155)) || confirmsWin(v(160), TuneVariant{Error: "x"}) {
		t.Error("only a clear second win counts")
	}
}

func TestExplainFailure(t *testing.T) {
	if f := explainFailure([]string{qwenRefusal}, 1, 8080); f.Action != "smaller" {
		t.Errorf("kv refusal: %+v", f)
	}
	if f := explainFailure([]string{"OSError: [WinError 10048] Only one usage of each socket address"}, 1, 8080); f.Action != "port" || f.Port <= 8080 {
		t.Errorf("port: %+v", f)
	}
	if f := explainFailure([]string{"[server] error: bad flag --foo", "bye"}, 78, 8080); !strings.Contains(f.Detail, "bad flag") {
		t.Errorf("generic: %+v", f)
	}
}

func TestPoolWorkerCandidates(t *testing.T) {
	if got := poolWorkerCandidates(4); !reflect.DeepEqual(got, []int{0}) {
		t.Errorf("4 cores: %v", got)
	}
	if got := poolWorkerCandidates(8); !reflect.DeepEqual(got, []int{0, 6, 4, 8}) {
		t.Errorf("8 cores: %v", got)
	}
	if got := poolWorkerCandidates(16); !reflect.DeepEqual(got, []int{0, 12, 8, 14}) {
		t.Errorf("16 cores: %v", got)
	}
}

func TestPickBestTPSAndConfirm(t *testing.T) {
	if got := pickBestTPS([]float64{100, 104, 99}); got != 0 {
		t.Errorf("within 5%% noise should keep baseline 0, got %d", got)
	}
	if got := pickBestTPS([]float64{100, 108, 112}); got != 2 {
		t.Errorf("expected clear winner 2, got %d", got)
	}
	if !confirmsTPSWin(100, 106) || confirmsTPSWin(100, 103) || confirmsTPSWin(0, 100) {
		t.Error("confirmsTPSWin threshold mismatch")
	}
}

func TestParseBenchJSON(t *testing.T) {
	sample := []byte(`some log line before json
{
  "results": [
    {"kind": "conv", "prompt_tokens": 500, "tokens": 200, "decode_ms": 1000, "tok_s": 200.0},
    {"kind": "struct", "prompt_tokens": 500, "tokens": 600, "decode_ms": 1500, "tok_s": 400.0},
    {"kind": "prefill", "depth_tokens": 16384, "prompt_tokens": 16384, "prompt_ms": 1000, "engine_tok_s": 16384.0}
  ]
}
`)
	dec, pref, pts, err := parseBenchJSON(sample)
	if err != nil {
		t.Fatalf("parseBenchJSON: %v", err)
	}
	// Weighted decode: (200+600) / (1.0+1.5) = 320.0 tok/s
	if dec != 320.0 || pref != 16384.0 || len(pts) != 3 {
		t.Errorf("got dec=%.1f pref=%.1f pts=%d", dec, pref, len(pts))
	}
}

func TestResetModelTuning(t *testing.T) {
	tmp := t.TempDir()
	a := &App{
		stateFile: tmp + "/state.json",
		state: AppState{
			FitOverrides:   map[string]map[string]interface{}{"a.basalt": {"pool-workers": 6, "expert-cache": 1000}, "b.basalt": {"pool-workers": 4}},
			ProbeOverrides: map[string]map[string]interface{}{"a.basalt": {"pool-workers": 4}},
			Measurements:   map[string]Measurement{"a.basalt": {Mode: "quick"}},
		},
	}
	if err := a.ResetModelTuning("a.basalt"); err != nil {
		t.Fatal(err)
	}
	if _, ok := a.state.FitOverrides["a.basalt"]; ok {
		t.Error("fit override for a.basalt not cleared")
	}
	if _, ok := a.state.ProbeOverrides["a.basalt"]; ok {
		t.Error("probe override for a.basalt not cleared")
	}
	if _, ok := a.state.Measurements["a.basalt"]; ok {
		t.Error("measurement for a.basalt not cleared")
	}
	if _, ok := a.state.FitOverrides["b.basalt"]; !ok {
		t.Error("b.basalt must remain untouched")
	}
}

func TestParseSSDExperts(t *testing.T) {
	if v, ok := parseSSDExperts("[server] warning: 1827 experts on SSD (5.7 GiB) · free 5.7 GiB RAM, or --gpu 0,1 --gpu-mode peer"); !ok || v != 5.7 {
		t.Errorf("got %v %v", v, ok)
	}
	if v, ok := parseSSDExperts("[server] warning: 1 expert on SSD (512 MiB)"); !ok || v != 0.5 {
		t.Errorf("MiB: got %v %v", v, ok)
	}
	if _, ok := parseSSDExperts("[server] placed   ram 47.7GiB 5.2s"); ok {
		t.Error("no experts on the SSD here")
	}
}

func TestRAMTooTight(t *testing.T) {
	noBudget := tuneSetting{NoBudget: true}
	for _, c := range []struct {
		name          string
		set           tuneSetting
		free, current float64
		want          bool
	}{
		{"no budget, 0.9 GiB above the guard", noBudget, 2.9, 2.9, true},
		{"no budget, plenty free", noBudget, 5.1, 2.9, false},
		{"no budget, not measured", noBudget, 0, 2.9, true},
		{"same RAM as the current setting", tuneSetting{ExpertCache: 900}, 2.9, 2.9, false},
		{"clearly more RAM than the current one", tuneSetting{ExpertCache: 900}, 2.3, 2.9, true},
		{"the current setting itself", tuneSetting{}, 2.9, 0, false},
	} {
		if got := ramTooTight(c.set, c.free, c.current, 2048); got != c.want {
			t.Errorf("%s: got %v", c.name, got)
		}
	}
}

func TestPickVariantSkipsUnusable(t *testing.T) {
	pt := []TunePoint{{1000, 100, 10}}
	vs := []TuneVariant{
		{Points: pt, Seconds: 100},
		{Points: pt, Seconds: 50, NoBudget: true, RAMTight: true},
		{Points: pt, Seconds: 40, NoVision: true},
	}
	if got := pickVariant(vs); got != 0 {
		t.Errorf("tight RAM or no pictures must not win, got %d", got)
	}
	vs[1].RAMTight = false
	if got := pickVariant(vs); got != 1 {
		t.Errorf("without the budget is faster and safe, got %d", got)
	}
	if !confirmsWin(vs[0], vs[1]) {
		t.Error("second round")
	}
	vs[1].RAMTight = true
	if confirmsWin(vs[0], vs[1]) {
		t.Error("too little RAM in the second round must not confirm")
	}
}

func TestWorthWithoutVision(t *testing.T) {
	if worthWithoutVision(0) || !worthWithoutVision(2.1) || worthWithoutVision(20) {
		t.Error("only a gap the picture encoder could fill counts")
	}
	if got := writeTPS([]TunePoint{{1, 1, 60}, {1, 1, 30}}); got != 40 {
		t.Errorf("writeTPS = %v", got)
	}
}

func TestFormWithoutVision(t *testing.T) {
	m := LocalModel{FileName: "a.basalt"}
	form := ServerConfigForm{Vision: "dynamic", MediaCache: true, ModelOverrides: map[string]ModelOverride{"a.basalt": {Vision: "dynamic", Slots: 1}}}
	got := formWithoutVision(form, m)
	if got.Vision != "off" || got.ModelOverrides["a.basalt"].Vision != "off" || got.ModelOverrides["a.basalt"].Slots != 1 {
		t.Errorf("got %+v", got.ModelOverrides)
	}
	if form.ModelOverrides["a.basalt"].Vision != "dynamic" {
		t.Error("the user's form must stay as it is")
	}
}

func TestRefusedCacheLimit(t *testing.T) {
	msg := "Basalt could not continue. Mistral-5-Nano did not load: mistral5: --expert-cache 2262: only 47 per layer fit (8.84 GiB free, 512 MiB reserve); use a smaller value or auto"
	if n, ok := refusedCacheLimit(msg); !ok || n != 47 {
		t.Errorf("got %d %v", n, ok)
	}
	if _, ok := refusedCacheLimit("Timed out waiting for Basalt."); ok {
		t.Error("another failure is not a limit")
	}
}

func TestDenseModelHasNoExpertTests(t *testing.T) {
	dense := LocalModel{FileName: "d.basalt", Arch: "museglimmer", PlanSummary: &ModelPlanSummary{Verdict: "fits"}}
	dense.ComputeCapabilities()
	if !dense.Dense || mayHaveRAMExperts(dense, dense.PlanSummary) || mayHaveRAMExperts(dense, nil) {
		t.Error("a dense model has no experts to tune")
	}
	moe := LocalModel{FileName: "m.basalt", Arch: "mistral5", PlanSummary: &ModelPlanSummary{TotalExperts: 14848, VRAMShare: 0.2}}
	moe.ComputeCapabilities()
	if moe.Dense || !mayHaveRAMExperts(moe, moe.PlanSummary) {
		t.Error("experts in RAM: CPU threads matter")
	}
	unknown := LocalModel{FileName: "u.basalt", Arch: "mistral5"}
	unknown.ComputeCapabilities()
	if unknown.Dense || !mayHaveRAMExperts(unknown, nil) {
		t.Error("without a plan nothing is known to be dense")
	}
	if tuneLabel(tuneSetting{Dense: true}) == tuneLabel(tuneSetting{}) {
		t.Error("a dense model has no default split")
	}
}
