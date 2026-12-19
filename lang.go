package main

import (
	"errors"
	"sync/atomic"
	"syscall"
)

// The interface and the manager's own messages exist in English and German.
// Every text stands next to its translation: tr("English", "Deutsch") here,
// the same in the frontend (lang.js). The engine's own log stays English.

var germanUI atomic.Bool

// tr picks the text for the chosen language. Both must hold the same format verbs.
func tr(en, de string) string {
	if germanUI.Load() {
		return de
	}
	return en
}

// systemLanguage is the Windows display language, reduced to what the manager offers.
func systemLanguage() string {
	id, _, _ := syscall.NewLazyDLL("kernel32.dll").NewProc("GetUserDefaultUILanguage").Call()
	if id&0x3ff == 0x07 { // LANG_GERMAN
		return "de"
	}
	return "en"
}

// initLanguage uses the saved choice, or the Windows language until one is made.
func (a *App) initLanguage() {
	lang := a.state.Language
	if lang != "de" && lang != "en" {
		lang = systemLanguage()
	}
	germanUI.Store(lang == "de")
}

// GetLanguage returns "en" or "de"; the frontend asks before it draws anything.
func (a *App) GetLanguage() string {
	return tr("en", "de")
}

// SetLanguage stores the choice. The frontend reloads itself afterwards.
func (a *App) SetLanguage(lang string) error {
	if lang != "de" && lang != "en" {
		return errors.New("unknown language: " + lang)
	}
	a.mu.Lock()
	a.state.Language = lang
	a.mu.Unlock()
	germanUI.Store(lang == "de")
	a.saveState()
	return nil
}
