package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// Signing in to Azure DevOps without a token of shiptop's own, in this order:
//   1. AZURE_DEVOPS_EXT_PAT, if set (the variable the az devops CLI uses)
//   2. the Azure CLI: az account get-access-token for Azure DevOps (a Microsoft Entra token)
//   3. Git Credential Manager: git credential fill for the organization, exactly as git asks it
// Nothing is stored by shiptop; tokens live in memory only.

const azDevOpsResource = "499b84ac-1321-427f-aa17-267ca6975798" // Azure DevOps' Entra application ID

type azAuth struct {
	header  string    // Authorization header value
	source  string    // where it came from, for messages
	expires time.Time // zero: unknown
	user    string    // git credential username (to approve it after a successful setup)
	pass    string
}

type azSource struct {
	name string
	get  func(o azOrg, interactive bool) (azAuth, error)
}

var azSources = []azSource{
	{"AZURE_DEVOPS_EXT_PAT", envPAT},
	{"Azure CLI", azCLIAuth},
	{"Git Credential Manager", gitAuth},
}

var errNoSource = errors.New("not available")

func envPAT(o azOrg, _ bool) (azAuth, error) {
	pat := strings.TrimSpace(os.Getenv("AZURE_DEVOPS_EXT_PAT"))
	if pat == "" {
		return azAuth{}, errNoSource
	}
	return azAuth{header: basicAuth("", pat), source: "AZURE_DEVOPS_EXT_PAT"}, nil
}

func basicAuth(user, pass string) string {
	return "Basic " + base64.StdEncoding.EncodeToString([]byte(user+":"+pass))
}

// authHeader: Microsoft Entra tokens are JWTs and go as Bearer; PATs go as Basic.
func authHeader(user, pass string) string {
	if strings.HasPrefix(pass, "eyJ") && strings.Count(pass, ".") == 2 {
		return "Bearer " + pass
	}
	return basicAuth(user, pass)
}

// runTool runs a helper program without letting it touch the terminal shiptop draws on.
func runTool(timeout time.Duration, stdin string, interactive bool, env []string, name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdin = strings.NewReader(stdin)
	cmd.Env = append(os.Environ(), env...)
	var out, errb bytes.Buffer
	cmd.Stdout = &out
	if interactive {
		cmd.Stderr = os.Stderr // shiptop --azdo runs in a normal terminal: let sign-in prompts through
	} else {
		cmd.Stderr = &errb
		detach(cmd)
	}
	err := cmd.Run()
	if ctx.Err() != nil {
		return nil, fmt.Errorf("%s did not answer within %s", name, timeout)
	}
	if err != nil {
		msg := strings.TrimSpace(errb.String())
		if i := strings.IndexByte(msg, '\n'); i >= 0 {
			msg = msg[:i]
		}
		if msg != "" {
			return nil, errors.New(msg)
		}
		return nil, err
	}
	return out.Bytes(), nil
}

// azCLIAuth asks the Azure CLI for a Microsoft Entra token for Azure DevOps.
func azCLIAuth(o azOrg, interactive bool) (azAuth, error) {
	az, err := exec.LookPath("az")
	if err != nil {
		return azAuth{}, errNoSource
	}
	out, err := runTool(40*time.Second, "", false, nil, az, "account", "get-access-token", "--resource", azDevOpsResource, "--output", "json")
	if err != nil {
		return azAuth{}, err
	}
	tok, exp, err := parseAzToken(out)
	if err != nil {
		return azAuth{}, err
	}
	return azAuth{header: "Bearer " + tok, source: "Azure CLI", expires: exp}, nil
}

// parseAzToken reads az account get-access-token output: accessToken plus expires_on (Unix seconds,
// newer CLIs) or expiresOn (local time "2006-01-02 15:04:05.000000", older ones).
func parseAzToken(b []byte) (string, time.Time, error) {
	var v struct {
		AccessToken string          `json:"accessToken"`
		ExpiresOn   string          `json:"expiresOn"`
		ExpiresOnTS json.RawMessage `json:"expires_on"`
	}
	if err := json.Unmarshal(b, &v); err != nil || v.AccessToken == "" {
		return "", time.Time{}, errors.New("unexpected answer from az")
	}
	var exp time.Time
	if ts := strings.Trim(string(v.ExpiresOnTS), `"`); ts != "" && ts != "null" {
		if n, err := strconv.ParseInt(ts, 10, 64); err == nil {
			exp = time.Unix(n, 0)
		}
	}
	if exp.IsZero() && v.ExpiresOn != "" {
		if t, err := time.ParseInLocation("2006-01-02 15:04:05.999999", v.ExpiresOn, time.Local); err == nil {
			exp = t
		}
	}
	return v.AccessToken, exp, nil
}

// gitAuth asks git's credential helpers (Git Credential Manager on Windows) for the organization's
// credential, the same request git makes for a clone. In the background no sign-in window may open.
func gitAuth(o azOrg, interactive bool) (azAuth, error) {
	git, err := exec.LookPath("git")
	if err != nil {
		return azAuth{}, errNoSource
	}
	var env []string
	if !interactive { // in the background no sign-in window and no password prompt may appear
		env = []string{"GCM_INTERACTIVE=never", "GIT_TERMINAL_PROMPT=0"}
	}
	out, err := runTool(90*time.Second, gitCredInput(o), interactive, env, git, "-c", "credential.useHttpPath=true", "credential", "fill")
	if err != nil {
		if !interactive { // in the background a helper may not ask, so "no sign-in" is what this means
			return azAuth{}, errors.New("git has no stored sign-in for " + o.Base + " (run shiptop --azdo " + o.Name + " once)")
		}
		var ee *exec.ExitError
		if errors.As(err, &ee) { // git said why on the terminal; the exit code itself tells nothing
			return azAuth{}, errors.New("git has no sign-in for " + o.Base)
		}
		return azAuth{}, err
	}
	user, pass := parseGitCred(out)
	if pass == "" {
		return azAuth{}, errors.New("git has no stored sign-in for " + o.Base)
	}
	return azAuth{header: authHeader(user, pass), source: "Git Credential Manager", user: user, pass: pass}, nil
}

func gitCredInput(o azOrg) string {
	s := "protocol=https\nhost=" + o.Host + "\n"
	if o.Path != "" {
		s += "path=" + o.Path + "\n"
	}
	return s + "\n"
}

func parseGitCred(b []byte) (user, pass string) {
	for _, l := range strings.Split(strings.ReplaceAll(string(b), "\r\n", "\n"), "\n") {
		k, v, ok := strings.Cut(l, "=")
		if !ok {
			continue
		}
		switch k {
		case "username":
			user = v
		case "password":
			pass = v
		}
	}
	return
}

// gitApprove tells the credential helper that the credential works, as git does after a fetch.
func gitApprove(o azOrg, a azAuth) {
	git, err := exec.LookPath("git")
	if err != nil || a.pass == "" {
		return
	}
	in := strings.TrimSuffix(gitCredInput(o), "\n") + "username=" + a.user + "\npassword=" + a.pass + "\n\n"
	runTool(30*time.Second, in, false, []string{"GCM_INTERACTIVE=never", "GIT_TERMINAL_PROMPT=0"}, git, "-c", "credential.useHttpPath=true", "credential", "approve")
}
