package cli

import (
	"net/http"

	"go.naywee.com/mankit/v5/ask"
	"go.naywee.com/mankit/v5/features"
	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/serve"
)

// Path is the root of the app's features over HTTP (G-STACK-4): GET answers as `feature list` does, and each switch is under it.
const Path = "/api/features"

// Routes are the thing feature on the app's server, which every app adds to its Site's routes beside mounting Command, with the same a and list; each calls the list as the CLI does:
// GET Path answers FeatureList as `feature list` does; POST Path/<id>/enable and POST Path/<id>/disable switch the feature as `feature enable <id>` and `feature disable <id>` do, and answer the list again.
// There is one pair of switches per feature the list holds, so an unknown id is serve's not_found.
// A switch asks first, as serve asks every change (a Question, then confirm=<id>, or confirm=yes with Bearer), with the words the CLI asks; only a feature a lock keeps closed or this machine's variable keeps off (refused) or one not there (not_found) is answered without a question,
// and any other failure asks with the route's own words, so nothing is written without a yes (ADR-S04); a request answered without a question switches nothing, refused with reason changed when switching would now go through. Each switch is Gated: serve asks it even where the app's Styles say Never because the app's own routes ask themselves.
func Routes(a serve.App, list *features.List) []serve.Route {
	show := func(w http.ResponseWriter, r *http.Request) {
		states, err := list.States()
		if err != nil {
			serve.WriteError(w, r, serve.StatusOf(err), err)
			return
		}
		serve.Write(w, r, http.StatusOK, ListKind, features.StateList(states))
	}
	routes := []serve.Route{{Pattern: http.MethodGet + " " + Path, Command: "feature list", Machine: true, Handler: show}}
	for _, id := range list.IDs() {
		for _, on := range []bool{true, false} {
			fallback := switchAction(a, id, on)
			routes = append(routes, serve.Route{
				Pattern: http.MethodPost + " " + Path + "/" + id + "/" + verb(on),
				Command: "feature " + verb(on),
				Machine: true,
				Action:  fallback,
				Gated:   true,
				ActionFor: func(*http.Request) (ask.Action, bool) {
					action, err := switching(a, list, id, on)
					if err != nil {
						return fallback, !problem.Is(err, problem.TypeRefused) && !problem.Is(err, problem.TypeNotFound)
					}
					return action, true
				},
				Handler: func(w http.ResponseWriter, r *http.Request) {
					// A yes covers the request, so what switching refuses is refused here too, as the CLI refuses it before asking;
					// a request that was not asked, as switching refused it then, switches nothing even when switching would now go through.
					_, err := switching(a, list, id, on)
					if !serve.Asked(r) {
						err = serve.Unasked("the feature "+id, err)
					}
					if err == nil {
						err = set(list, id, on)
					}
					if err != nil {
						serve.WriteError(w, r, serve.StatusOf(err), err)
						return
					}
					show(w, r)
				},
			})
		}
	}
	return routes
}
