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
