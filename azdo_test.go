package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"time"
)

// fakeADO answers like dev.azure.com for organization "contoso": the signed-in user "me" (token
// "good"), one team, pull requests for the user and the team, and comment threads.
func fakeADO(t *testing.T, teamsAllowed bool) (*httptest.Server, *[]string) {
	var calls []string
	now := time.Now().UTC()
	pr := func(id int, title, author string, created time.Time, reviewers ...map[string]any) map[string]any {
		return map[string]any{
			"pullRequestId": id, "title": title, "status": "active", "isDraft": id == 3, "mergeStatus": map[bool]string{true: "conflicts", false: "succeeded"}[id == 2],
			"creationDate": created.Format("2006-01-02T15:04:05.0000000Z"),
			"createdBy":    map[string]any{"id": author, "displayName": strings.ToUpper(author)},
			"repository":   map[string]any{"id": "repo-1", "name": "web app", "project": map[string]any{"id": "proj-1", "name": "My Project"}},
			"reviewers":    reviewers,
		}
	}
	rev := func(id string, vote int, required, container bool) map[string]any {
		return map[string]any{"id": id, "displayName": id, "vote": vote, "isRequired": required, "isContainer": container}
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.URL.Path+"?"+r.URL.RawQuery)
		if r.Header.Get("X-TFS-FedAuthRedirect") != "Suppress" {
			t.Errorf("request without X-TFS-FedAuthRedirect: %s", r.URL)
		}
		if r.Header.Get("Authorization") != "Bearer good" { // what Azure DevOps does without the header: a sign-in page
			w.Header().Set("Content-Type", "text/html")
			w.WriteHeader(203)
			fmt.Fprint(w, "<html>sign in</html>")
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		var v any
		switch {
		case r.URL.Path == "/contoso/_apis/connectionData":
			v = map[string]any{"authenticatedUser": map[string]any{"id": "me", "providerDisplayName": "Manu"}}
		case r.URL.Path == "/contoso/_apis/teams":
			if r.URL.Query().Get("$mine") != "true" {
				t.Errorf("teams without $mine=true")
			}
			if !teamsAllowed {
				w.WriteHeader(401)
				return
			}
			v = map[string]any{"value": []any{map[string]any{"id": "team-a", "name": "Team A", "projectName": "My Project"}}}
		case r.URL.Path == "/contoso/_apis/git/pullrequests":
			qv := r.URL.Query()
			if qv.Get("searchCriteria.status") != "active" || qv.Get("api-version") != "7.1" {
				t.Errorf("unexpected query %s", r.URL.RawQuery)
			}
			switch qv.Get("searchCriteria.reviewerId") {
			case "me":
				v = map[string]any{"value": []any{
					pr(1, "Fix login", "anna", now.Add(-2*time.Hour), rev("me", 0, true, false)),
					pr(2, "Bump deps", "ben", now.Add(-30*time.Hour), rev("me", 10, false, false)),
					pr(9, "My own change", "me", now, rev("me", 0, false, false)),
				}}
			case "team-a":
				v = map[string]any{"value": []any{
					pr(3, "New API", "carl", now.Add(-time.Hour), rev("team-a", 0, true, true)),
					pr(1, "Fix login", "anna", now.Add(-2*time.Hour), rev("me", 0, true, false), rev("team-a", 0, false, true)),
				}}
			default:
				v = map[string]any{"value": []any{}}
			}
		case strings.HasSuffix(r.URL.Path, "/threads"):
			switch r.URL.Path {
			case "/contoso/proj-1/_apis/git/repositories/repo-1/pullRequests/1/threads":
				v = map[string]any{"value": []any{
					map[string]any{"status": "active", "comments": []any{map[string]any{"commentType": "text"}}},
					map[string]any{"status": "pending", "comments": []any{map[string]any{"commentType": "text"}}},
					map[string]any{"status": "fixed", "comments": []any{map[string]any{"commentType": "text"}}},
					map[string]any{"status": "active", "isDeleted": true, "comments": []any{map[string]any{"commentType": "text"}}},
					map[string]any{"comments": []any{map[string]any{"commentType": "system"}}},
				}}
			case "/contoso/proj-1/_apis/git/repositories/repo-1/pullRequests/2/threads":
				v = map[string]any{"value": []any{}}
			default:
				w.WriteHeader(500)
				fmt.Fprint(w, `{"message":"boom"}`)
				return
			}
		default:
			w.WriteHeader(404)
			fmt.Fprint(w, `{"message":"not found"}`)
			return
		}
		json.NewEncoder(w).Encode(v)
	}))
	t.Cleanup(srv.Close)
	return srv, &calls
}

func withSources(t *testing.T, src ...azSource) {
	old := azSources
	azSources = src
	t.Cleanup(func() { azSources = old })
}

func token(tok string) func(azOrg, bool) (azAuth, error) {
	return func(azOrg, bool) (azAuth, error) { return azAuth{header: "Bearer " + tok, source: tok}, nil }
}

func TestAzFetch(t *testing.T) {
	srv, _ := fakeADO(t, true)
	withSources(t, azSource{"refused", token("bad")}, azSource{"works", token("good")})
	s := &azSession{org: azOrg{Name: "contoso", Base: srv.URL + "/contoso"}}
	var log []string
	prs, err := s.fetchOrg(false, func(m string) { log = append(log, m) })
	if err != nil {
		t.Fatal(err)
	}
	if s.auth.source != "works" || s.meName != "Manu" {
		t.Fatalf("signed in with %q as %q; log %q", s.auth.source, s.meName, log)
	}
	sortPRs(prs)
	got := []string{}
	for _, p := range prs {
		got = append(got, fmt.Sprintf("%d vote=%d req=%v via=%q open=%d draft=%v conflicts=%v", p.ID, p.MyVote, p.Required, p.Via, p.Comments, p.Draft, p.Conflicts))
	}
	want := []string{
		`3 vote=0 req=true via="Team A" open=-1 draft=true conflicts=false`, // waiting for me, required, newest
		`1 vote=0 req=true via="" open=2 draft=false conflicts=false`,       // direct beats the team; 2 open threads
		`2 vote=10 req=false via="" open=0 draft=false conflicts=true`,      // already approved: last
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if u := prs[1].URL; u != srv.URL+"/contoso/My%20Project/_git/web%20app/pullrequest/1" {
		t.Fatalf("url %s", u)
	}
}

func TestAzTeamsNotReadable(t *testing.T) {
	srv, _ := fakeADO(t, false)
	withSources(t, azSource{"Git Credential Manager", token("good")})
	s := &azSession{org: azOrg{Name: "contoso", Base: srv.URL + "/contoso"}}
	prs, err := s.fetchOrg(false, func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	if len(prs) != 2 || !strings.Contains(s.teamsErr, "may not read teams") || !strings.Contains(s.teamsErr, "azreposCredentialType oauth") {
		t.Fatalf("%d PRs, note %q", len(prs), s.teamsErr)
	}
}

func TestAzSignInRefused(t *testing.T) {
	srv, _ := fakeADO(t, true)
	withSources(t, azSource{"Azure CLI", token("bad")}, azSource{"Git Credential Manager", token("worse")})
	s := &azSession{org: azOrg{Name: "contoso", Base: srv.URL + "/contoso"}}
	_, err := s.fetchOrg(false, func(string) {})
	if err == nil || !strings.Contains(err.Error(), "Azure CLI") || !strings.Contains(err.Error(), "tenant") || !strings.Contains(err.Error(), "Git Credential Manager") {
		t.Fatalf("error should name both refused sign-ins: %v", err)
	}
	withSources(t, azSource{"Azure CLI", func(azOrg, bool) (azAuth, error) { return azAuth{}, errNoSource }})
	if _, err := (&azSession{org: s.org}).fetchOrg(false, func(string) {}); err == nil || !strings.Contains(err.Error(), "no sign-in found") {
		t.Fatalf("no source at all: %v", err)
	}
}

func TestAzExpiredTokenSignsInAgain(t *testing.T) {
	srv, _ := fakeADO(t, true)
	n := 0
	withSources(t, azSource{"Azure CLI", func(azOrg, bool) (azAuth, error) {
		n++
		return azAuth{header: "Bearer good", source: "Azure CLI", expires: time.Now().Add(2 * time.Minute)}, nil
	}})
	s := &azSession{org: azOrg{Name: "contoso", Base: srv.URL + "/contoso"}}
	s.fetchOrg(false, func(string) {})
	s.fetchOrg(false, func(string) {})
	if n != 2 {
		t.Fatalf("a token that expires within 5 minutes should be renewed before each refresh (got %d sign-ins)", n)
	}
}

func TestAzNewPRNotice(t *testing.T) {
	azConfigure([]string{"contoso"})
	defer azConfigure(nil)
	a := azPR{Key: "contoso/r/1", ID: 1, Title: "first", Author: "anna"}
	b := azPR{Key: "contoso/r/2", ID: 2, Title: "second", Author: "ben"}
	azApply(azResult{PRs: []azPR{a}})
	if !AZ.blinkUntil.IsZero() || len(AZ.newAt) != 0 {
		t.Fatal("what is there at start is not new")
	}
	azApply(azResult{PRs: []azPR{b, a}})
	if _, ok := AZ.newAt[b.Key]; !ok || time.Until(AZ.blinkUntil) <= 0 || !strings.Contains(S.Msg, "second") {
		t.Fatalf("a new pull request should blink and be announced: %q", S.Msg)
	}
	azApply(azResult{Errs: []string{"contoso: offline"}})
	if len(AZ.PRs) != 2 {
		t.Fatal("an error should keep the last list")
	}
}

func TestParseOrg(t *testing.T) {
	for in, want := range map[string]string{
		"contoso":                                   "https://dev.azure.com/contoso",
		"https://dev.azure.com/contoso":             "https://dev.azure.com/contoso",
		"dev.azure.com/contoso/Project/_git/r":      "https://dev.azure.com/contoso",
		"https://dev.azure.com/contoso/My%20P/_git": "https://dev.azure.com/contoso",
		"https://contoso.visualstudio.com/P":        "https://contoso.visualstudio.com",
	} {
		o, err := parseOrg(in)
		if err != nil || o.Base != want {
			t.Errorf("%q: %+v %v", in, o, err)
		}
	}
	for _, bad := range []string{"", "a b", "http://dev.azure.com/x", "https://github.com/x", "https://dev.azure.com/", "../x"} {
		if _, err := parseOrg(bad); err == nil {
			t.Errorf("%q should be refused", bad)
		}
	}
}

func TestParseAzToken(t *testing.T) {
	tok, exp, err := parseAzToken([]byte(`{"accessToken":"eyJ0.a.b","expiresOn":"2026-11-30 11:20:00.000000","expires_on":1796034000,"tokenType":"Bearer"}`))
	if err != nil || tok != "eyJ0.a.b" || exp.Unix() != 1796034000 {
		t.Fatalf("%q %v %v", tok, exp, err)
	}
	_, exp, _ = parseAzToken([]byte(`{"accessToken":"x","expiresOn":"2026-11-30 11:20:00.000000"}`))
	if exp.Format("2006-01-02 15:04") != "2026-11-30 11:20" {
		t.Fatalf("older az output: %v", exp)
	}
	if _, _, err := parseAzToken([]byte(`Please run 'az login'`)); err == nil {
		t.Fatal("garbage should fail")
	}
}

func TestAuthHeader(t *testing.T) {
	if h := authHeader("PersonalAccessToken", "abc123"); h != "Basic UGVyc29uYWxBY2Nlc3NUb2tlbjphYmMxMjM=" {
		t.Fatal(h)
	}
	if h := authHeader("x", "eyJhbGc.eyJzdWI.sig"); h != "Bearer eyJhbGc.eyJzdWI.sig" {
		t.Fatal(h)
	}
}

// git credential fill really asks the configured helper, with the organization as path.
func TestGitCredentialFill(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	helper := `!f() { while read l; do case "$l" in path=*) p="${l#path=}";; "") break;; esac; done; echo "username=$p"; echo "password=eyJx.y.z"; }; f`
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "credential.helper")
	t.Setenv("GIT_CONFIG_VALUE_0", helper)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	o, _ := parseOrg("contoso")
	a, err := gitAuth(o, false)
	if err != nil {
		t.Fatal(err)
	}
	if a.user != "contoso" || a.header != "Bearer eyJx.y.z" {
		t.Fatalf("helper got path %q, header %q", a.user, a.header)
	}
	if runtime.GOOS == "windows" && errors.Is(err, errNoSource) {
		t.Skip()
	}
}

func TestOpenThreads(t *testing.T) {
	ts := []adoThread{{Status: "active"}, {Status: "closed"}, {Status: "pending"}, {Status: "byDesign"}, {Status: "active", IsDeleted: true}}
	if n := openThreads(ts); n != 2 {
		t.Fatalf("%d open", n)
	}
}
