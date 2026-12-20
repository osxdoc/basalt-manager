package main

import "testing"

func TestParseActivity(t *testing.T) {
	act, ok := parseActivity([]byte(`data: {"live":{"state":"generating","phase":"answering","tok_s":58.2,"prompt_tokens":70},"experts_map":{"kind":"experts","routed":[0,2.5],"tier":[0,3]},"engine":{"expert_slots":870,"expert_total":14848,"ram_experts_mib":46407,"spill":{"experts":2117}},"hardware":{"disk_read_mb":258.5}}` + "\n"))
	if !ok || act.State != "generating" || act.TokensPerS != 58.2 || act.PromptTokens != 70 || len(act.Routed) != 2 || len(act.Tier) != 2 ||
		act.InVRAM != 870 || act.InRAM != 11861 || act.OnSSD != 2117 || act.RAMExpertsMiB != 46407 || act.DiskReadMB != 258.5 {
		t.Fatalf("got %+v %v", act, ok)
	}
	act, ok = parseActivity([]byte(`data: {"live":{"state":"idle","phase":null,"tok_s":null,"prompt_tokens":null},"experts_map":null}`))
	if !ok || act.State != "idle" || act.Routed != nil || act.InRAM != 0 {
		t.Fatalf("got %+v %v", act, ok)
	}
	for _, line := range []string{"", ": ping", "event: x", "data: {", `data: {"live":null}`} {
		if _, ok := parseActivity([]byte(line)); ok {
			t.Errorf("%q must be ignored", line)
		}
	}
}
