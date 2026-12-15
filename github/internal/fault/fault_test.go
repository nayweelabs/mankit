package fault

import (
	"strings"
	"testing"
	"time"

	"go.naywee.com/mankit/v5/problem"
)

func TestWords(t *testing.T) {
	until := time.Date(2030, 1, 2, 3, 4, 5, 0, time.Local)
	cases := []struct {
		fault      Fault
		fix        string
		typ        string
		reason     string
		detailEnds string
	}{
		{Fault{Kind: Token, Call: Repo, Args: []string{"o/r"}, Token: true}, "nw-x token set", problem.TypeRefused, ReasonToken, "o/r: GitHub refused the token: it is wrong, expired or revoked; nw-x token set"},
		{Fault{Kind: Token, Call: WhoAmI}, "nw-x token set", problem.TypeRefused, ReasonToken, "the token's account: no GitHub token is set; nw-x token set"},
		{Fault{Kind: Token, Call: WhoAmI}, "", problem.TypeRefused, ReasonToken, "no GitHub token is set; set a GitHub token"},
		{Fault{Kind: Unread, Call: Repo, Args: []string{"o/r"}, Said: "keychain locked"}, "nw-x token set", problem.TypeRefused, ReasonToken, "o/r: the GitHub token cannot be read (keychain locked); nw-x token set"},
		{Fault{Kind: NotAllowed, Call: Repo, Args: []string{"o/r"}, Need: []string{"contents=read"}}, "nw-x token set", problem.TypeRefused, ReasonNotAllowed, "it needs contents=read; nw-x token set"},
		{Fault{Kind: RateLimited, Call: Repo, Args: []string{"o/r"}, Until: until}, "", problem.TypeRefused, ReasonRateLimited, "asked again after 03:04:05"},
		{Fault{Kind: Moved, Call: Repo, Args: []string{"o/r"}, NewName: "o/new"}, "", problem.TypeNotFound, ReasonMoved, "now o/new; change its name where it is set"},
		{Fault{Kind: Offline, Call: Repo, Args: []string{"o/r"}}, "", problem.TypeFailed, ReasonOffline, "check the network"},
		{Fault{Kind: Failed, Call: Repo, Args: []string{"o/r"}, Said: "500"}, "", problem.TypeFailed, ReasonFailed, "(500); try again later"},
		{Fault{Kind: NotFound, Call: Repo, Args: []string{"o/r"}}, "nw-x token set", problem.TypeNotFound, "", "if it is private, set a token: nw-x token set"},
		{Fault{Kind: NotFound, Call: Repo, Args: []string{"o/r"}}, "", problem.TypeNotFound, "", "if it is private, a GitHub token is needed"},
		{Fault{Kind: NotFound, Call: Repo, Args: []string{"o/r"}, Token: true}, "nw-x token set", problem.TypeNotFound, "", "check what it can see: nw-x token set"},
		{Fault{Kind: NotFound, Call: Repo, Args: []string{"o/r"}, Token: true}, "", problem.TypeNotFound, "", "o/r was not found with the token; check what it can see"},
		{Fault{Kind: NotFound, Call: Releases, Args: []string{"o/x"}}, "", problem.TypeNotFound, "", "the releases of o/x were not found; if it is private, a GitHub token is needed"},
		{Fault{Kind: NotFound, Call: Tags, Args: []string{"o/x"}, Token: true}, "nw-x token set", problem.TypeNotFound, "", "the tags of o/x were not found with the token; check what it can see: nw-x token set"},
		{Fault{Kind: NotFound, Call: DownloadAsset, Args: []string{"o/r", "v1", "x"}, Token: true, Seen: true}, "nw-x token set", problem.TypeNotFound, "", "x in o/r v1 was not found"},
		{Fault{Kind: Duplicate, Call: CreateLabel, Args: []string{"o/r", "epic:x"}, Token: true}, "", problem.TypeRefused, ReasonDuplicate, "the new label epic:x in o/r: it is already there"},
		{Fault{Kind: Moved, Call: AddLabel, Args: []string{"o/r", "3", "x"}, NewName: "o/new"}, "", problem.TypeNotFound, ReasonMoved, "the label x for o/r#3: the repository is now o/new; change its name where it is set"},
		{Fault{Kind: NotFound, Call: Runners, Args: []string{"o"}, Token: true}, "", problem.TypeNotFound, "", "the self-hosted runners of o were not found with the token; check what it can see"},
		{Fault{Kind: NotFound, Call: Pull, Args: []string{"o/r", "9"}, Token: true}, "", problem.TypeNotFound, "", "pull request o/r#9 was not found with the token; check what it can see"},
		{Fault{Kind: Stopped, Call: Repo, Args: []string{"o/r"}, Said: "context canceled"}, "", problem.TypeFailed, "", "o/r: the call was stopped (context canceled)"},
	}
	for _, c := range cases {
		f := c.fault.Failure(c.fix)
		if f.Type != c.typ || f.Reason != c.reason || !strings.HasSuffix(f.Detail, c.detailEnds) {
			t.Errorf("%+v said %s/%s %q; want %s/%s ending %q", c.fault, f.Type, f.Reason, f.Detail, c.typ, c.reason, c.detailEnds)
		}
		if f.Until != c.fault.Until || f.NewName != c.fault.NewName || strings.Join(f.Need, ",") != strings.Join(c.fault.Need, ",") {
			t.Errorf("%+v lost what a program needs: %+v", c.fault, f)
		}
	}
}

func TestWhatOfEveryCall(t *testing.T) {
	cases := []struct {
		call string
		args []string
		want string
	}{
		{LatestRelease, []string{"o/r"}, "the latest release of o/r"},
		{Releases, []string{"o/r"}, "the releases of o/r"},
		{ReleaseByTag, []string{"o/r", "v1"}, "the release v1 of o/r"},
		{DownloadAsset, []string{"o/r", "v1", "a.zip"}, "a.zip in o/r v1"},
		{Repo, []string{"o/r"}, "o/r"},
		{Tags, []string{"o/r"}, "the tags of o/r"},
		{WhoAmI, nil, "the token's account"},
		{OrgRepos, []string{"o"}, "the repositories of o"},
		{Pulls, []string{"o/r"}, "the pull requests of o/r"},
		{Pull, []string{"o/r", "3"}, "pull request o/r#3"},
		{Reviews, []string{"o/r", "3"}, "the reviews of o/r#3"},
		{SearchPulls, []string{"org:o label:x"}, `the pull requests found by "org:o label:x"`},
		{Branches, []string{"o/r"}, "the branches of o/r"},
		{Commits, []string{"o/r", ""}, "the commits of o/r at the default branch"},
		{Commits, []string{"o/r", "feat/x"}, "the commits of o/r at feat/x"},
		{Commit, []string{"o/r", "abc"}, "commit abc of o/r"},
		{Compare, []string{"o/r", "main", "feat/x"}, "main...feat/x in o/r"},
		{Ref, []string{"o/r", "heads/main"}, "heads/main of o/r"},
		{Contents, []string{"o/r", "go.mod", "v1"}, "go.mod of o/r at v1"},
		{Dir, []string{"o/r", ".github/workflows", ""}, "the folder .github/workflows of o/r at the default branch"},
		{Runs, []string{"o/r"}, "the workflow runs of o/r"},
		{Jobs, []string{"o/r", "7"}, "the jobs of run 7 in o/r"},
		{CheckRuns, []string{"o/r", "abc"}, "the check runs of abc in o/r"},
		{Status, []string{"o/r", "abc"}, "the status of abc in o/r"},
		{Variable, []string{"o/r", "V"}, "the variable V of o/r"},
		{OrgVariables, []string{"o/r"}, "the organization variables of o/r"},
		{Runners, []string{"o"}, "the self-hosted runners of o"},
		{RepoLabels, []string{"o/r"}, "the labels of o/r"},
		{Label, []string{"o/r", "x"}, "the label x of o/r"},
		{PullLabels, []string{"o/r", "3"}, "the labels of o/r#3"},
		{CreateLabel, []string{"o/r", "x"}, "the new label x in o/r"},
		{EditLabel, []string{"o/r", "x"}, "the label x of o/r"},
		{AddLabel, []string{"o/r", "3", "x"}, "the label x for o/r#3"},
		{RemoveLabel, []string{"o/r", "3", "x"}, "the label x on o/r#3"},
		{Probe, []string{"o/r"}, "what the token may do in o/r"},
	}
	for _, c := range cases {
		if got := (Fault{Call: c.call, Args: c.args}).What(); got != c.want {
			t.Errorf("What of %s %v = %q; want %q", c.call, c.args, got, c.want)
		}
	}
}

func TestUnsafe(t *testing.T) {
	for _, s := range []string{"go.mod", ".github/workflows", "heads/feat/x", "v1.0.0", ".hidden"} {
		if f := Unsafe("path", s); f != nil {
			t.Errorf("Unsafe(%q) = %v; want it taken", s, f)
		}
	}
	for _, s := range []string{"", ".", "..", "a/../b", "/a", "a/", "a//b"} {
		if f := Unsafe("path", s); f == nil || f.Type != problem.TypeRefused {
			t.Errorf("Unsafe(%q) = %v; want it refused", s, f)
		}
	}
	for _, s := range []string{"a/b", "epic:x", "a b", "/"} {
		if f := UnsafeName("label", s); f != nil {
			t.Errorf("UnsafeName(%q) = %v; want it taken", s, f)
		}
	}
	for _, s := range []string{"", ".", ".."} {
		if f := UnsafeName("label", s); f == nil || f.Type != problem.TypeRefused {
			t.Errorf("UnsafeName(%q) = %v; want it refused", s, f)
		}
	}
}
