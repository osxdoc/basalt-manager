package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"net/http"
	"time"
)

// EngineActivity is what the engine is doing right now, for the animation on the
// model page. Routed holds the lookups a second of the engine's 576 expert groups;
// it is empty for models whose engine sends no expert map (Mistral in v0.9.0).
type EngineActivity struct {
	State        string    `json:"state"` // idle, reading, generating
	Phase        string    `json:"phase"`
	TokensPerS   float64   `json:"tokensPerS"`
	PromptTokens int       `json:"promptTokens"`
	Routed       []float64 `json:"routed,omitempty"`
	Tier         []int     `json:"tier,omitempty"` // home of each group: 0 VRAM, 1 another card, 2 RAM, 3 SSD
	// Where the model's experts are held; all zero when the engine does not say.
	InVRAM        int     `json:"inVram"`
	InRAM         int     `json:"inRam"`
	OnSSD         int     `json:"onSsd"`
	RAMExpertsMiB int     `json:"ramExpertsMib,omitempty"`
	DiskReadMB    float64 `json:"diskReadMb"`
}

// parseActivity reads one line of the engine page's event stream.
func parseActivity(line []byte) (EngineActivity, bool) {
	data, ok := bytes.CutPrefix(line, []byte("data:"))
	if !ok {
		return EngineActivity{}, false
	}
	var msg struct {
		Live *struct {
			State  string  `json:"state"`
			Phase  string  `json:"phase"`
			TokS   float64 `json:"tok_s"`
			Prompt int     `json:"prompt_tokens"`
		} `json:"live"`
		Experts *struct {
			Kind   string    `json:"kind"`
			Routed []float64 `json:"routed"`
			Tier   []int     `json:"tier"`
		} `json:"experts_map"`
		Engine struct {
			Slots         int `json:"expert_slots"`
			Total         int `json:"expert_total"`
			RAMExpertsMiB int `json:"ram_experts_mib"`
			Spill         *struct {
				Experts int `json:"experts"`
			} `json:"spill"`
		} `json:"engine"`
		Hardware struct {
			DiskRead float64 `json:"disk_read_mb"`
		} `json:"hardware"`
	}
	if json.Unmarshal(data, &msg) != nil || msg.Live == nil {
		return EngineActivity{}, false
	}
	act := EngineActivity{State: msg.Live.State, Phase: msg.Live.Phase, TokensPerS: msg.Live.TokS, PromptTokens: msg.Live.Prompt, DiskReadMB: msg.Hardware.DiskRead}
	if msg.Experts != nil {
		act.Tier = msg.Experts.Tier
		if msg.Experts.Kind != "weights" {
			act.Routed = msg.Experts.Routed
		}
	}
	if e := msg.Engine; e.Total > 0 && e.Slots > 0 {
		act.InVRAM = min(e.Slots, e.Total)
		if e.Spill != nil {
			act.OnSSD = min(e.Spill.Experts, e.Total-act.InVRAM)
		}
		act.InRAM = e.Total - act.InVRAM - act.OnSSD
	}
	if msg.Engine.RAMExpertsMiB > 0 {
		act.RAMExpertsMiB = msg.Engine.RAMExpertsMiB
	}
	return act, true
}

// followActivity listens to the stream the engine's own page uses, about one
// message a second, and reconnects whenever a server is up.
func (a *App) followActivity() {
	for {
		select {
		case <-a.stopPoll:
			return
		case <-time.After(2 * time.Second):
		}
		if a.engineUp.Load() {
			a.readActivity(func(act EngineActivity) {
				if act.RAMExpertsMiB > 0 {
					a.noteObservedRAMExpertsGiB(float64(act.RAMExpertsMiB) / 1024.0)
				}
				a.emitEvent("engine:activity", act)
			})
		}
	}
}

func (a *App) readActivity(emit func(EngineActivity)) {
	base, apiKey := a.serverWebBaseAndKey()
	req, err := http.NewRequest("GET", base+"/api/state/stream", nil)
	if err != nil {
		return
	}
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	resp, err := (&http.Client{}).Do(req) // no timeout: the stream stays open until the server ends
	if err != nil {
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return
	}
	r := bufio.NewReaderSize(resp.Body, 64<<10)
	for {
		line, err := r.ReadBytes('\n')
		if act, ok := parseActivity(line); ok {
			emit(act)
		}
		if err != nil {
			return
		}
	}
}
