package githubtest_test

import (
	"testing"

	"go.naywee.com/mankit/v5/github"
	"go.naywee.com/mankit/v5/github/githubtest"
)

func TestFake(t *testing.T) {
	githubtest.Run(t, githubtest.Harness{Open: func(t *testing.T, f *githubtest.Fake, token github.TokenSource, onMoved func(old, new github.Repo)) githubtest.GitHub {
		f.Token, f.OnMoved = token, onMoved
		return f
	}})
}

func TestREST(t *testing.T) {
	githubtest.Run(t, githubtest.Harness{Open: func(t *testing.T, f *githubtest.Fake, token github.TokenSource, onMoved func(old, new github.Repo)) githubtest.GitHub {
		srv := githubtest.NewServer(t, f)
		c, err := github.Open(github.Config{API: srv.API(), Web: srv.Web(), Token: token, OnMoved: onMoved})
		if err != nil {
			t.Fatal(err)
		}
		return c
	}})
}
