package prefs

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"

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
// PUT ConfirmPath/<type>/<style> is `config set confirm.<type> <style>`, one route per type the app uses: default puts the type back to its default;
// PUT ConfirmPath with the body {"styles": {"<type>": "<style>"}} (contracts mankit/v3 confirm-put) sets several types as one change, asked once, as a page saves them.
// It asks first with the CLI's words, as a settings change serve asks (a Question, then confirm=<id>, or confirm=yes with Bearer), and answers ConfirmList again;
// a style that is not one, or a body not of that shape, is refused 400, out_of_range, without a question, and nothing is written. It is Gated, as mankit's own routes are, so it asks in the user's style.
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
	refuse := func(w http.ResponseWriter, r *http.Request, err error) {
		serve.WriteError(w, r, http.StatusBadRequest, problem.Fail(problem.TypeRefused, "out_of_range", err.Error()))
	}
	set := func(w http.ResponseWriter, r *http.Request, pairs []pair, err error) {
		if err != nil {
			refuse(w, r, err)
			return
		}
		if err := o.set(pairs); err != nil {
			serve.WriteError(w, r, http.StatusInternalServerError, err)
			return
		}
		writeConfirm(w, r, o)
	}
	routes = append(routes, serve.Route{
		Pattern: http.MethodPut + " " + ConfirmPath,
		Command: "config set",
		Action:  o.action(nil),
		Gated:   true,
		ActionFor: func(r *http.Request) (ask.Action, bool) {
			pairs, err := o.styles(r)
			return o.action(pairs), err == nil
		},
		Handler: func(w http.ResponseWriter, r *http.Request) {
			pairs, err := o.styles(r)
			set(w, r, pairs, err)
		},
	})
	for _, t := range o.Types {
		one := func(r *http.Request) ([]pair, error) {
			p := pair{t, r.PathValue("style")}
			return []pair{p}, checkConfirm(o.Types, string(t), p.style)
		}
		routes = append(routes, serve.Route{
			Pattern: http.MethodPut + " " + ConfirmPath + "/" + string(t) + "/{style}",
			Command: "config set",
			Action:  o.action([]pair{{t, "<style>"}}),
			Gated:   true,
			ActionFor: func(r *http.Request) (ask.Action, bool) {
				pairs, err := one(r)
				return o.action(pairs), err == nil
			},
			Handler: func(w http.ResponseWriter, r *http.Request) {
				pairs, err := one(r)
				set(w, r, pairs, err)
			},
		})
	}
	return routes
}

// pair is one type and the style a PUT sets for it.
type pair struct {
	t     ask.Type
	style string
}

// styles are the pairs of a PUT ConfirmPath body {"styles": {"<type>": "<style>"}}, in the order of o.Types, or why the body is refused: not that shape, empty, a type the app does not use or a style that is not one.
func (o Options) styles(r *http.Request) ([]pair, error) {
	var body struct {
		Styles map[string]string `json:"styles"`
	}
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil {
		return nil, fmt.Errorf("the body is not {\"styles\": {\"<type>\": \"<style>\"}}: %v", err)
	}
	if len(body.Styles) == 0 {
		return nil, errors.New("the body sets no style")
	}
	var pairs []pair
	for t, style := range body.Styles {
		if err := checkConfirm(o.Types, t, style); err != nil {
			return nil, err
		}
	}
	for _, t := range o.Types {
		if style, ok := body.Styles[string(t)]; ok {
			pairs = append(pairs, pair{t, style})
		}
	}
	return pairs, nil
}

// action is the change pairs make, asked with the CLI's words, as one settings change.
func (o Options) action(pairs []pair) ask.Action {
	said := make([]string, len(pairs))
	for i, p := range pairs {
		said[i] = fmt.Sprintf("%s%s to %s", confirmKey, p.t, p.style)
	}
	if len(said) == 0 {
		said = []string{"confirm.<type> to <style>"}
	}
	return ask.Action{Type: ask.Settings, What: fmt.Sprintf("set %s in %s", strings.Join(said, ", "), o.Config())}
}

// set writes pairs, default for a type's default, after the Asker's Migrate when it has one, as the CLI runs it after the yes: a Migrate that fails is warned about on stderr, and the change is still made.
func (o Options) set(pairs []pair) error {
	if o.Asker.Migrate != nil {
		if err := o.Asker.Migrate(); err != nil {
			fmt.Fprintf(os.Stderr, "warning: old files not copied: %v\n", err)
		}
	}
	for _, p := range pairs {
		style := p.style
		if style == UseDefault {
			style = "" // settings' word for the default
		}
		if err := settings.Set(o.Config(), nil, confirmKey+string(p.t), style); err != nil {
			return err
		}
	}
	return nil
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
