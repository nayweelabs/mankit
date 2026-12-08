package cli

import (
	"io"
	"net/http"

	"go.naywee.com/mankit/v5/ask"
	"go.naywee.com/mankit/v5/features"
	"go.naywee.com/mankit/v5/licenses"
	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/serve"
)

// Path is the app's license over HTTP: GET answers as `license show` does (G-STACK-4).
const Path = "/api/license"

// ListPath is the root of the app's licenses over HTTP (G-STACK-4): one root, as every route with an id or a change is under it.
const ListPath = "/api/licenses"

// Routes are the thing license on the app's server, which every app adds to its Site's routes beside mounting Command, with the same c and list; each calls the Checker as the CLI does (ADR-L8):
// GET Path answers LicenseShow as `license show` does; GET ListPath answers LicenseList as `license list` does; GET ListPath/{id} answers License as `license show <id>` does; POST ListPath takes a license file as its body and keeps it as `license add <file>` does, with org=true for --org; POST ListPath/{id}/use makes the license active as `license use <id>` does; DELETE ListPath/{id} takes it away as `license remove <id>` does.
// A change asks first, as serve asks every change (a Question, then confirm=<id>, or confirm=yes with Bearer), with the words the CLI asks; only a file refused, or a license that is not there, is answered without a question, and any other failure asks with the route's own words, so nothing is written without a yes (ADR-S04); a request answered without a question writes nothing, refused with reason changed when the change would now go through. Each change is Gated: serve asks it even where the app's Styles say Never because the app's own routes ask themselves.
// The yes covers the request, not what was shown: a license file replaced between the question and the yes is removed as it is then.
func Routes(c *licenses.Checker, list *features.List) []serve.Route {
	show := func(w http.ResponseWriter, r *http.Request) {
		s, err := c.Show(list)
		if err != nil {
			serve.WriteError(w, r, serve.StatusOf(err), err)
			return
		}
		serve.Write(w, r, http.StatusOK, licenses.ShowKind, s)
	}
	// changed answers a change that was made: the show, or an error saying the change stands when the show fails; a failed change is answered with its error.
	changed := func(w http.ResponseWriter, r *http.Request, done string, err error) {
		if err != nil {
			serve.WriteError(w, r, serve.StatusOf(err), err)
			return
		}
		if _, err := c.Show(list); err != nil {
			err = problem.Fail(problem.TypeFailed, "", "the license was "+done+", but showing it failed: "+err.Error())
			serve.WriteError(w, r, serve.StatusOf(err), err)
			return
		}
		show(w, r)
	}
	// asks is the action a change asks, from the CLI's words, or the route's own when they cannot be made: no question at all for a refused file or a license not there (quiet).
	asks := func(fallback ask.Action, action ask.Action, err error, quiet string) (ask.Action, bool) {
		if err != nil {
			return fallback, !problem.Is(err, quiet)
		}
		return action, true
	}
	org := func(r *http.Request) bool { return r.URL.Query().Get("org") == "true" }
	add := ask.Action{Type: ask.Settings, What: "keep a license and make it the active license of this app", Name: "license"}
	use := ask.Action{Type: ask.Settings, What: "make a license the active license of this app", Name: "license"}
	remove := ask.Action{Type: ask.Settings, What: "remove a license; the trial stays", Name: "license"}
	return []serve.Route{
		{Pattern: http.MethodGet + " " + Path, Command: "license show", Machine: true, Handler: show},
		{Pattern: http.MethodGet + " " + ListPath, Command: "license list", Machine: true, Handler: func(w http.ResponseWriter, r *http.Request) {
			l, err := c.List()
			if err != nil {
				serve.WriteError(w, r, serve.StatusOf(err), err)
				return
			}
			serve.Write(w, r, http.StatusOK, licenses.ListKind, l)
		}},
		{Pattern: http.MethodGet + " " + ListPath + "/{id}", Command: "license show", Machine: true, Handler: func(w http.ResponseWriter, r *http.Request) {
			l, err := c.License(r.PathValue("id"))
			if err != nil {
				serve.WriteError(w, r, serve.StatusOf(err), err)
				return
			}
			serve.Write(w, r, http.StatusOK, licenses.LicenseKind, l)
		}},
		{
			Pattern: http.MethodPost + " " + ListPath,
			Command: "license add",
			Machine: true,
			Action:  add,
			Gated:   true,
			ActionFor: func(r *http.Request) (ask.Action, bool) {
				raw, err := io.ReadAll(r.Body)
				if err != nil {
					return add, true
				}
				action, err := adding(c, raw, org(r))
				return asks(add, action, err, problem.TypeRefused)
			},
			Handler: func(w http.ResponseWriter, r *http.Request) {
				raw, err := io.ReadAll(r.Body)
				if err == nil && !serve.Asked(r) {
					_, err = adding(c, raw, org(r))
					err = serve.Unasked("the license file", err)
				}
				if err == nil {
					_, err = c.Add(r.Context(), raw, org(r))
				}
				changed(w, r, "kept", err)
			},
		},
		{
			Pattern: http.MethodPost + " " + ListPath + "/{id}/use",
			Command: "license use",
			Machine: true,
			Action:  use,
			Gated:   true,
			ActionFor: func(r *http.Request) (ask.Action, bool) {
				action, err := using(c, r.PathValue("id"))
				if problem.Is(err, problem.TypeNotFound) {
					return use, false
				}
				return asks(use, action, err, problem.TypeRefused)
			},
			Handler: func(w http.ResponseWriter, r *http.Request) {
				var err error
				if !serve.Asked(r) {
					_, err = using(c, r.PathValue("id"))
					err = serve.Unasked("the license "+r.PathValue("id"), err)
				}
				if err == nil {
					_, err = c.Use(r.Context(), r.PathValue("id"))
				}
				changed(w, r, "made active", err)
			},
		},
		{
			Pattern: http.MethodDelete + " " + ListPath + "/{id}",
			Command: "license remove",
			Machine: true,
			Action:  remove,
			Gated:   true,
			ActionFor: func(r *http.Request) (ask.Action, bool) {
				_, action, err := removing(c, r.PathValue("id"))
				return asks(remove, action, err, problem.TypeNotFound)
			},
			Handler: func(w http.ResponseWriter, r *http.Request) {
				shown, err := c.Removing(r.PathValue("id"))
				if !serve.Asked(r) {
					err = serve.Unasked("the license "+r.PathValue("id"), err)
				}
				if err == nil {
					err = c.Remove(r.Context(), shown)
				}
				changed(w, r, "removed", err)
			},
		},
	}
}
