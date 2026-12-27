package handlers

import "github.com/CarlSinclair/csuit-libs/appui"

func ResetCSPForTest() { invalidateCSP() }

// AppRules is how the app reads the pages.
func (a *App) AppRules() *appui.RuleSet { return a.appRules() }
