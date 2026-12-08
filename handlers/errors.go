package handlers

import (
	"net/http"
	"strings"

	"github.com/CarlSinclair/csuit-libs/errorpage"
)

func (a *App) errorPages() errorpage.Config {
	return errorpage.Config{
		Raw: func(r *http.Request) bool {
			p := r.URL.Path
			return strings.HasPrefix(p, "/api/") || isStatic(p) || isFederation(p) || isMachineAPI(p) || strings.HasPrefix(p, "/media/")
		},
		Render: func(w http.ResponseWriter, r *http.Request, data map[string]interface{}) {
			code, _ := data["Code"].(int)
			key := "err.internal"
			switch {
			case code == http.StatusNotFound:
				key = "err.not_found"
			case code == http.StatusForbidden:
				key = "err.forbidden"
			case code >= 400 && code < 500:
				key = "err.bad_request"
			}
			a.errorPage(errorpage.HeaderSent(w), r, code, key)
		},
	}
}
