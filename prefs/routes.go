package prefs

import (
	"fmt"
	"net/http"

	"go.naywee.com/mankit/v5/ask"
	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/serve"
	"go.naywee.com/mankit/v5/settings"
)

// The paths of prefs on the app's server (G-STACK-4).
const (
	ConfirmPath  = "/api/confirm"
	LocationPath = "/api/locations"
)

// Routes are prefs on the app's server, which every app adds to its Site's routes beside AddTo, with the same o:
// GET ConfirmPath answers ConfirmList as `confirm list` does, and GET LocationPath answers LocationList as `location list` does.
// PUT ConfirmPath/<type>/<style> is `config set confirm.<type> <style>`, one route per type the app uses: default puts the type back to its default.
// It asks first with the CLI's words, as a settings change serve asks (a Question, then confirm=<id>, or confirm=yes with Bearer), and answers ConfirmList again;
// a style that is not one is refused 400, out_of_range, without a question, and nothing is written. It is Gated, as mankit's own routes are, so it asks in the user's style.
func Routes(o Options) []serve.Route {
	routes := []serve.Route{
		{Pattern: http.MethodGet + " " + ConfirmPath, Command: "confirm list", Handler: func(w http.ResponseWriter, r *http.Request) { writeConfirm(w, r, o) }},
		{Pattern: http.MethodGet + " " + LocationPath, Command: "location list", Handler: func(w http.ResponseWriter, r *http.Request) {
			locs, err := o.locations()
			if err != nil {
				serve.WriteError(w, r, http.StatusInternalServerError, err)
				return
			}
			serve.Write(w, r, http.StatusOK, LocationKind, locs)
		}},
	}
	for _, t := range o.Types {
		key := confirmKey + string(t)
		action := func(style string) ask.Action {
			return ask.Action{Type: ask.Settings, What: fmt.Sprintf("set %s to %s in %s", key, style, o.Config())}
		}
		routes = append(routes, serve.Route{
			Pattern: http.MethodPut + " " + ConfirmPath + "/" + string(t) + "/{style}",
			Command: "config set",
			Action:  action("<style>"),
			Gated:   true,
			ActionFor: func(r *http.Request) (ask.Action, bool) {
				style := r.PathValue("style")
				return action(style), checkConfirm(o.Types, string(t), style) == nil
			},
			Handler: func(w http.ResponseWriter, r *http.Request) {
				style := r.PathValue("style")
				if err := checkConfirm(o.Types, string(t), style); err != nil {
					serve.WriteError(w, r, http.StatusBadRequest, problem.Fail(problem.TypeRefused, "out_of_range", err.Error()))
					return
				}
				if style == UseDefault {
					style = "" // settings' word for the default
				}
				if err := settings.Set(o.Config(), nil, key, style); err != nil {
					serve.WriteError(w, r, http.StatusInternalServerError, err)
					return
				}
				writeConfirm(w, r, o)
			},
		})
	}
	return routes
}

// writeConfirm answers ConfirmList as `confirm list` does.
func writeConfirm(w http.ResponseWriter, r *http.Request, o Options) {
	list, err := o.confirmList()
	if err != nil {
		serve.WriteError(w, r, http.StatusInternalServerError, err)
		return
	}
	serve.Write(w, r, http.StatusOK, ConfirmKind, list)
}
