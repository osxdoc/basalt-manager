package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// A translation with other format verbs would print garbage, and go vet cannot see it.
func TestTranslationsKeepFormatVerbs(t *testing.T) {
	verb := regexp.MustCompile(`%[-+#0]*[\d.]*[a-zA-Z%]`)
	files, _ := filepath.Glob("*.go")
	found := 0
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		fset := token.NewFileSet()
		tree, err := parser.ParseFile(fset, f, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(tree, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			if id, ok := call.Fun.(*ast.Ident); !ok || id.Name != "tr" || len(call.Args) != 2 {
				return true
			}
			var text [2]string
			for i, arg := range call.Args {
				lit, ok := arg.(*ast.BasicLit)
				if !ok {
					t.Errorf("%s: tr needs plain strings", fset.Position(call.Pos()))
					return true
				}
				text[i], _ = strconv.Unquote(lit.Value)
			}
			found++
			en, de := verb.FindAllString(text[0], -1), verb.FindAllString(text[1], -1)
			if strings.Join(en, " ") != strings.Join(de, " ") {
				t.Errorf("%s: verbs differ: %v and %v", fset.Position(call.Pos()), en, de)
			}
			return true
		})
	}
	if found < 100 {
		t.Fatalf("found only %d translated texts", found)
	}
}

func TestLanguageChoiceIsSavedAndUsed(t *testing.T) {
	defer germanUI.Store(false)
	dir := t.TempDir()
	a := &App{stateFile: filepath.Join(dir, "manager_state.json")}
	if err := a.SetLanguage("de"); err != nil {
		t.Fatal(err)
	}
	if got := tuneLabel(tuneSetting{}); got != "Standard-Aufteilung" {
		t.Fatalf("German text expected, got %q", got)
	}
	germanUI.Store(false)
	b := &App{stateFile: a.stateFile}
	b.state = b.loadState()
	b.initLanguage()
	if b.GetLanguage() != "de" {
		t.Fatal("the saved language was not used")
	}
	if a.SetLanguage("fr") == nil {
		t.Fatal("an unknown language must be refused")
	}
}
