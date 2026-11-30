package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// The pull requests panel: Azure DevOps pull requests that wait for your review — you are a
// reviewer yourself or through one of your teams, like the "Assigned to me" tab — with your vote,
// open comment threads and age. Read only: Enter opens the pull request in the browser.

type azOrg struct {
	Name       string
	Base       string // https://dev.azure.com/contoso  or  https://contoso.visualstudio.com
	Host, Path string // for git credential fill
}

var orgNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,49}$`)

// azService is https://dev.azure.com; SHIPTOP_AZDO_BASE points it at a local fake for testing.
var azService = func() string {
	if b := strings.TrimRight(os.Getenv("SHIPTOP_AZDO_BASE"), "/"); b != "" {
		return b
	}
	return "https://dev.azure.com"
}()

// parseOrg accepts "contoso", "https://dev.azure.com/contoso[/…]" or "https://contoso.visualstudio.com[/…]".
func parseOrg(s string) (azOrg, error) {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "dev.azure.com/") {
		s = "https://" + s
	}
	if !strings.Contains(s, "://") {
		if !orgNameRe.MatchString(s) {
			return azOrg{}, fmt.Errorf("%q is not an Azure DevOps organization name", s)
		}
		return azOrg{s, azService + "/" + s, "dev.azure.com", s}, nil
	}
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "https" {
		return azOrg{}, fmt.Errorf("%q is not an https address", s)
	}
	host := strings.ToLower(u.Host)
	switch {
	case host == "dev.azure.com":
		name := strings.Split(strings.Trim(u.Path, "/"), "/")[0]
		if !orgNameRe.MatchString(name) {
			return azOrg{}, fmt.Errorf("no organization in %q", s)
		}
		return azOrg{name, azService + "/" + name, "dev.azure.com", name}, nil
	case strings.HasSuffix(host, ".visualstudio.com"):
		name := strings.TrimSuffix(host, ".visualstudio.com")
		if !orgNameRe.MatchString(name) || strings.Contains(name, ".") {
			return azOrg{}, fmt.Errorf("no organization in %q", s)
		}
		return azOrg{name, "https://" + host, host, ""}, nil
	}
	return azOrg{}, fmt.Errorf("%q is not on dev.azure.com or visualstudio.com", s)
}

// ---- REST ----

var (
	errAuth      = errors.New("sign-in refused")
	errForbidden = errors.New("no permission")
	azHTTP       = &http.Client{Timeout: 25 * time.Second}
)

type azSession struct {
	org      azOrg
	auth     azAuth
	skip     map[string]bool // sources that failed in this round
	me       string
	meName   string
	teams    []azTeam
	teamsAt  time.Time
	teamsErr string
}

type azTeam struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	ProjectName string `json:"projectName"`
}

func (s *azSession) get(u string, v any) error {
	req, err := http.NewRequest("GET", u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", s.auth.header)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "shiptop/"+version)
	req.Header.Set("X-TFS-FedAuthRedirect", "Suppress") // 401 instead of a 203 sign-in page
	resp, err := azHTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return err
	}
	ct, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	switch {
	case resp.StatusCode == 401 || resp.StatusCode == 203 || resp.StatusCode == 200 && ct != "application/json":
		return errAuth
	case resp.StatusCode == 403:
		return errForbidden
	case resp.StatusCode >= 300:
		var m struct {
			Message string `json:"message"`
		}
		json.Unmarshal(body, &m)
		if m.Message == "" {
			m.Message = http.StatusText(resp.StatusCode)
		}
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, trunc(m.Message, 120))
	}
	return json.Unmarshal(body, v)
}

type adoIdentity struct {
	ID          string `json:"id"`
	DisplayName string `json:"displayName"`
}

type adoReviewer struct {
	adoIdentity
	Vote        int           `json:"vote"`
	IsRequired  bool          `json:"isRequired"`
	IsContainer bool          `json:"isContainer"`
	VotedFor    []adoIdentity `json:"votedFor"`
}

type adoPR struct {
	ID          int         `json:"pullRequestId"`
	Title       string      `json:"title"`
	IsDraft     bool        `json:"isDraft"`
	MergeStatus string      `json:"mergeStatus"`
	Created     time.Time   `json:"creationDate"`
	CreatedBy   adoIdentity `json:"createdBy"`
	Repository  struct {
		ID      string `json:"id"`
		Name    string `json:"name"`
		Project struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"project"`
	} `json:"repository"`
	Reviewers []adoReviewer `json:"reviewers"`
}

type adoThread struct {
	Status    string `json:"status"`
	IsDeleted bool   `json:"isDeleted"`
	Comments  []struct {
		CommentType string `json:"commentType"`
		IsDeleted   bool   `json:"isDeleted"`
	} `json:"comments"`
}

// openThreads counts comment threads that still need an answer (active or pending); system
// threads (votes, pushes) and deleted ones don't count.
func openThreads(ts []adoThread) int {
	n := 0
	for _, t := range ts {
		if t.IsDeleted || (t.Status != "active" && t.Status != "pending") {
			continue
		}
		if len(t.Comments) > 0 && t.Comments[0].CommentType == "system" {
			continue
		}
		n++
	}
	return n
}

type azPR struct {
	Key, Org            string
	ID                  int
	Title, Repo, Author string
	Draft, Conflicts    bool
	Required            bool
	Created             time.Time
	MyVote              int
	Via                 string // team that brought it to you; "" = you are a reviewer yourself
	Comments            int    // open threads, -1 = unknown
	URL                 string
}

// signIn finds a credential the organization accepts (see azdo_auth.go for the order).
func (s *azSession) signIn(interactive bool, log func(string)) error {
	var notes []string
	for _, src := range azSources {
		if s.skip[src.name] {
			continue
		}
		a, err := src.get(s.org, interactive)
		if errors.Is(err, errNoSource) {
			continue
		}
		if err != nil {
			notes = append(notes, src.name+": "+err.Error())
			log(src.name + ": " + err.Error())
			s.skip[src.name] = true
			continue
		}
		a.source = src.name
		s.auth = a
		var cd struct {
			AuthenticatedUser struct {
				ID                  string `json:"id"`
				ProviderDisplayName string `json:"providerDisplayName"`
			} `json:"authenticatedUser"`
		}
		err = s.get(s.org.Base+"/_apis/connectionData", &cd)
		if err == nil && cd.AuthenticatedUser.ID != "" {
			s.me, s.meName = cd.AuthenticatedUser.ID, cd.AuthenticatedUser.ProviderDisplayName
			log("signed in with " + src.name + " as " + s.meName)
			return nil
		}
		if err == nil {
			err = errAuth
		}
		if !errors.Is(err, errAuth) { // network trouble: no point trying other sign-ins
			return err
		}
		msg := src.name + ": " + s.org.Base + " refused the sign-in"
		if src.name == "Azure CLI" {
			msg += " (is az signed in to the organization's tenant?)"
		}
		notes = append(notes, msg)
		log(msg)
		s.skip[src.name] = true
		s.auth = azAuth{}
	}
	if len(notes) == 0 {
		return errors.New("no sign-in found: install the Azure CLI (az login) or Git for Windows")
	}
	return errors.New(strings.Join(notes, " · "))
}

func q(base, path string, kv ...string) string {
	v := url.Values{}
	for i := 0; i+1 < len(kv); i += 2 {
		v.Set(kv[i], kv[i+1])
	}
	return base + path + "?" + v.Encode()
}

// fetchOrg returns the pull requests waiting for the signed-in user in one organization.
func (s *azSession) fetchOrg(interactive bool, log func(string)) ([]azPR, error) {
	if s.skip == nil {
		s.skip = map[string]bool{}
	}
	expiring := !s.auth.expires.IsZero() && time.Until(s.auth.expires) < 5*time.Minute
	if s.auth.header == "" || s.me == "" || expiring {
		s.skip = map[string]bool{}
		if err := s.signIn(interactive, log); err != nil {
			return nil, err
		}
	}
	if time.Since(s.teamsAt) > 30*time.Minute {
		var r struct {
			Value []azTeam `json:"value"`
		}
		err := s.get(q(s.org.Base, "/_apis/teams", "$mine", "true", "$top", "500", "api-version", "7.1-preview.3"), &r)
		s.teamsAt, s.teams, s.teamsErr = time.Now(), r.Value, ""
		if err != nil {
			why := err.Error()
			if errors.Is(err, errAuth) || errors.Is(err, errForbidden) {
				why = "this sign-in may not read teams"
			}
			s.teams = nil
			s.teamsErr = "your teams could not be read (" + why + ") — only reviews assigned to you directly"
			if s.auth.source == "Git Credential Manager" {
				s.teamsErr += "; az login, or `git config --global credential.azreposCredentialType oauth`, gives shiptop access to your teams"
			}
			log(s.teamsErr)
		}
	}
	teamName := map[string]string{}
	ids := []string{s.me}
	for _, t := range s.teams {
		teamName[t.ID] = t.Name
		ids = append(ids, t.ID)
	}
	byKey := map[string]adoPR{}
	var order []string
	for i, id := range ids {
		var r struct {
			Value []adoPR `json:"value"`
		}
		err := s.get(q(s.org.Base, "/_apis/git/pullrequests", "searchCriteria.reviewerId", id, "searchCriteria.status", "active", "$top", "200", "api-version", "7.1"), &r)
		if errors.Is(err, errAuth) && i == 0 {
			s.auth, s.me = azAuth{}, "" // token expired or revoked: sign in again next time
		}
		if err != nil {
			return nil, err
		}
		for _, p := range r.Value {
			k := p.Repository.ID + "/" + fmt.Sprint(p.ID)
			if _, ok := byKey[k]; !ok && p.CreatedBy.ID != s.me {
				byKey[k] = p
				order = append(order, k)
			}
		}
	}
	out := make([]azPR, 0, len(order))
	for _, k := range order {
		p := byKey[k]
		pr := azPR{Key: s.org.Name + "/" + k, Org: s.org.Name, ID: p.ID, Title: p.Title, Repo: p.Repository.Name,
			Author: p.CreatedBy.DisplayName, Draft: p.IsDraft, Conflicts: p.MergeStatus == "conflicts",
			Created: p.Created, Comments: -1,
			URL: s.org.Base + "/" + url.PathEscape(p.Repository.Project.Name) + "/_git/" + url.PathEscape(p.Repository.Name) + "/pullrequest/" + fmt.Sprint(p.ID)}
		direct := false
		for _, r := range p.Reviewers {
			if r.ID == s.me {
				direct, pr.MyVote = true, r.Vote
				pr.Required = pr.Required || r.IsRequired
			} else if n, ok := teamName[r.ID]; ok {
				if pr.Via == "" {
					pr.Via = n
				}
				pr.Required = pr.Required || r.IsRequired
			}
		}
		if direct {
			pr.Via = ""
		}
		out = append(out, pr)
	}
	// open comment threads, a few requests at a time
	var wg sync.WaitGroup
	sem := make(chan struct{}, 4)
	for i := range out {
		p := byKey[order[i]]
		wg.Add(1)
		sem <- struct{}{}
		go func(i int, p adoPR) {
			defer wg.Done()
			defer func() { <-sem }()
			var r struct {
				Value []adoThread `json:"value"`
			}
			path := "/" + p.Repository.Project.ID + "/_apis/git/repositories/" + p.Repository.ID + "/pullRequests/" + fmt.Sprint(p.ID) + "/threads"
			if s.get(q(s.org.Base, path, "api-version", "7.1"), &r) == nil {
				out[i].Comments = openThreads(r.Value)
			}
		}(i, p)
	}
	wg.Wait()
	return out, nil
}

// sortPRs: the ones still waiting for your vote first, required ones before optional, newest first.
func sortPRs(l []azPR) {
	sort.SliceStable(l, func(i, j int) bool {
		a, b := l[i], l[j]
		if (a.MyVote == 0) != (b.MyVote == 0) {
			return a.MyVote == 0
		}
		if a.Required != b.Required {
			return a.Required
		}
		return a.Created.After(b.Created)
	})
}

// ---- state (owned by the main loop) ----

type azResult struct {
	PRs   []azPR
	Errs  []string
	Notes []string
}

var AZ struct {
	Orgs       []azOrg
	sessions   map[string]*azSession // used only by the one fetch goroutine at a time
	PRs        []azPR
	Errs       []string
	Notes      []string
	At         time.Time
	Busy       bool
	Next       time.Time
	Loaded     bool
	Sel        string
	Scroll     int
	Follow     bool
	seen       map[string]bool
	newAt      map[string]time.Time
	blinkUntil time.Time
}

var azResC = make(chan azResult, 1)

const azEvery = 60 * time.Second

func azConfigure(names []string) {
	AZ.Orgs = nil
	for _, n := range names {
		if o, err := parseOrg(n); err == nil {
			AZ.Orgs = append(AZ.Orgs, o)
		}
	}
	AZ.sessions = map[string]*azSession{}
	AZ.seen, AZ.newAt = map[string]bool{}, map[string]time.Time{}
	AZ.Loaded, AZ.Next = false, time.Time{}
}

func azShown() bool {
	if V.Edit {
		return hasPanel(E.Tree, "prs")
	}
	return hasPanel(currentTree(L.W, L.H), "prs")
}

// azTick starts a refresh when it is due and the panel is on screen.
func azTick() {
	if len(AZ.Orgs) == 0 || AZ.Busy || time.Now().Before(AZ.Next) || !azShown() {
		return
	}
	AZ.Busy = true
	orgs := AZ.Orgs
	sess := AZ.sessions
	go func() {
		azResC <- azFetchAll(orgs, sess, false, func(string) {})
	}()
}

func azFetchAll(orgs []azOrg, sess map[string]*azSession, interactive bool, log func(string)) azResult {
	var res azResult
	for _, o := range orgs {
		s := sess[o.Name]
		if s == nil {
			s = &azSession{org: o}
			sess[o.Name] = s
		}
		prs, err := s.fetchOrg(interactive, log)
		if err != nil {
			res.Errs = append(res.Errs, o.Name+": "+err.Error())
			continue
		}
		if s.teamsErr != "" {
			res.Notes = append(res.Notes, s.teamsErr)
		}
		res.PRs = append(res.PRs, prs...)
	}
	sortPRs(res.PRs)
	return res
}

func azApply(r azResult) {
	AZ.Busy = false
	AZ.Next = time.Now().Add(azEvery)
	AZ.Errs, AZ.Notes = r.Errs, r.Notes
	if len(r.Errs) > 0 && len(r.PRs) == 0 && len(AZ.PRs) > 0 && len(r.Errs) == len(AZ.Orgs) {
		return // offline for a moment: keep showing the last list
	}
	AZ.At = time.Now()
	var fresh []azPR
	keys := map[string]bool{}
	for _, p := range r.PRs {
		keys[p.Key] = true
		if AZ.Loaded && !AZ.seen[p.Key] {
			fresh = append(fresh, p)
			AZ.newAt[p.Key] = time.Now()
		}
		AZ.seen[p.Key] = true
	}
	AZ.PRs = r.PRs
	if AZ.Sel != "" && !keys[AZ.Sel] {
		AZ.Sel = ""
	}
	if len(fresh) > 0 { // a new review request: tell the user
		AZ.blinkUntil = time.Now().Add(6 * time.Second)
		if len(fresh) == 1 {
			say(OK, "new pull request to review: “"+trunc(fresh[0].Title, 50)+"” by "+fresh[0].Author, false)
		} else {
			say(OK, fmt.Sprintf("%d new pull requests to review", len(fresh)), false)
		}
	}
	AZ.Loaded = true
}

func prIndex(key string) int {
	for i, p := range AZ.PRs {
		if p.Key == key {
			return i
		}
	}
	return -1
}

func prMove(d int) {
	if len(AZ.PRs) == 0 {
		return
	}
	i := prIndex(AZ.Sel)
	if i < 0 {
		i = clampi(AZ.Scroll, 0, len(AZ.PRs)-1)
		switch {
		case d > 0:
			d--
		case d < 0:
			d++
		}
	}
	AZ.Sel = AZ.PRs[clampi(i+d, 0, len(AZ.PRs)-1)].Key
	AZ.Follow = true
}

func prOpen() {
	i := prIndex(AZ.Sel)
	if i < 0 {
		say(DIM, "select a pull request first (↑ ↓)", false)
		return
	}
	p := AZ.PRs[i]
	delete(AZ.newAt, p.Key)
	if err := openURL(p.URL); err != nil {
		say(WARN, "could not open the browser: "+err.Error(), false)
		return
	}
	say(OK, fmt.Sprintf("opened pull request %d in the browser", p.ID), false)
}

// ---- panel ----

const CPR = 0x3a8ee6

var hitPR rowHit
var hitPRKeys []string

func fAge(d time.Duration) string {
	switch {
	case d < time.Hour:
		return fmt.Sprintf("%dm", maxi(0, int(d.Minutes())))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
	return fmt.Sprintf("%dd", int(d.Hours()/24))
}

func voteGlyph(v int) (string, uint32) {
	switch {
	case v >= 10:
		return "✓", OK
	case v >= 5:
		return "✓", 0x7fd6c2 // approved with suggestions
	case v <= -10:
		return "✗", BAD
	case v < 0:
		return "↺", WARN // waiting for author
	}
	return "·", DIM
}

func drawPRs(sc *Screen, x, y, w, h int) {
	col := boxCol(CPR, "prs")
	if time.Now().Before(AZ.blinkUntil) && time.Now().UnixMilli()/400%2 == 0 {
		col = lerp(col, 0xffffff, .6)
	}
	sc.Box(x, y, w, h, col)
	right := []Seg{{fmt.Sprint(len(AZ.PRs)), TITLE, false}, {" to review", DIM, false}}
	if len(AZ.Orgs) == 0 {
		right = nil
	}
	rx := x + w - 1
	if right != nil {
		rx = sc.LabelR(x+w-2, y, true, col, right...)
	}
	if t := fitSegs([]Seg{{"⁸", HI, false}, {"pull requests", TITLE, true}}, rx-1-(x+2), 2); len(t) > 0 {
		sc.Label(x+2, y, true, col, t...)
	}
	ix, iy, iw, ih := x+1, y+1, w-2, h-2
	hitPR, hitPRKeys = rowHit{R: Rect{ix, iy, iw, ih}}, nil
	if len(AZ.Orgs) == 0 {
		lines := []struct {
			t string
			c uint32
		}{
			{"Azure DevOps pull requests waiting for your review.", FG},
			{"Set up once in a terminal:", DIM},
			{"  shiptop --azdo YOUR-ORGANIZATION", HI},
			{"It signs in with your Azure CLI login or your Git sign-in.", DIM},
		}
		for i, l := range lines {
			if i < ih {
				sc.Str(ix+1, iy+i, l.t, l.c, iw-2)
			}
		}
		return
	}
	status := "updating…"
	if !AZ.At.IsZero() {
		ago := time.Since(AZ.At)
		status = "updated " + fAge(ago) + " ago"
		if ago < time.Minute {
			status = fmt.Sprintf("updated %ds ago", int(ago.Seconds()))
		}
		if AZ.Busy {
			status = "updating…"
		}
	}
	sx := sc.LabelR(x+w-2, y+h-1, false, col, Seg{status, DIM, false})
	hint := []Seg{{"↑↓", HI, false}, {" select  ", DIM, false}, {"Enter", HI, false}, {" open in browser", DIM, false}}
	if t := fitSegs(hint, sx-1-(x+2), 0); len(t) > 0 {
		sc.Label(x+2, y+h-1, false, col, t...)
	}
	row := iy
	for _, e := range AZ.Errs {
		if row < iy+ih {
			sc.Str(ix+1, row, "⚠ "+e, WARN, iw-2)
			row++
		}
	}
	for _, n := range AZ.Notes {
		if row < iy+ih {
			sc.Str(ix+1, row, n, DIM, iw-2)
			row++
		}
	}
	if !AZ.Loaded && len(AZ.Errs) == 0 {
		if row < iy+ih {
			sc.Str(ix+1, row, "signing in to Azure DevOps…", DIM, iw-2)
		}
		return
	}
	if len(AZ.PRs) == 0 {
		if AZ.Loaded && row < iy+ih {
			sc.Str(ix+1, row, "nothing waiting for your review", DIM, iw-2)
		}
		return
	}
	inner := iw - 2
	use := []pcol{{"author", "Author", 16, false}, {"cmt", "Open", 4, true}, {"age", "Age", 4, true}}
	width := func(cs []pcol) int {
		n := 0
		for _, c := range cs {
			n += c.w + 1
		}
		return n
	}
	for _, k := range []string{"author", "cmt"} { // dropped while the title gets too narrow
		if inner-3-width(use) >= 20 {
			break
		}
		var keep []pcol
		for _, c := range use {
			if c.key != k {
				keep = append(keep, c)
			}
		}
		use = keep
	}
	tw := maxi(4, inner-3-width(use))
	cx0 := ix + 1
	sc.Bold(cx0, row, "Me", TITLE, 0)
	sc.Bold(cx0+3, row, "Pull request", TITLE, tw)
	px := cx0 + 3 + tw + 1
	for _, c := range use {
		if c.right {
			sc.Bold(px+c.w-rlen(c.title), row, c.title, TITLE, 0)
		} else {
			sc.Bold(px, row, c.title, TITLE, c.w)
		}
		px += c.w + 1
	}
	row++
	nrows := iy + ih - row
	if nrows <= 0 {
		return
	}
	idx := prIndex(AZ.Sel)
	if AZ.Follow && idx >= 0 {
		if idx < AZ.Scroll {
			AZ.Scroll = idx
		}
		if idx >= AZ.Scroll+nrows {
			AZ.Scroll = idx - nrows + 1
		}
	}
	AZ.Follow = false
	AZ.Scroll = clampi(AZ.Scroll, 0, maxi(0, len(AZ.PRs)-nrows))
	hitPR.Y0 = row
	multiOrg := len(AZ.Orgs) > 1
	for r := 0; r < nrows && AZ.Scroll+r < len(AZ.PRs); r++ {
		p := AZ.PRs[AZ.Scroll+r]
		hitPRKeys = append(hitPRKeys, p.Key)
		hitPR.Keys = append(hitPR.Keys, uintptr(len(hitPRKeys)-1))
		ry := row + r
		sel := p.Key == AZ.Sel
		fg := uint32(FG)
		if sel {
			sc.SetBG(ix, ry, iw, SEL)
			fg = TITLE
		}
		g, gc := voteGlyph(p.MyVote)
		sc.Str(cx0, ry, g, gc, 0)
		if p.Required {
			sc.Str(cx0+1, ry, "*", HI, 0)
		}
		segs := []Seg{}
		if multiOrg {
			segs = append(segs, Seg{p.Org + " · ", DIM, false})
		}
		if t, ok := AZ.newAt[p.Key]; ok && time.Since(t) < 10*time.Minute {
			segs = append(segs, Seg{"new ", HI, true})
		}
		if p.Draft {
			segs = append(segs, Seg{"draft ", DIM, false})
		}
		segs = append(segs, Seg{strings.TrimSpace(p.Title), fg, sel})
		if p.Conflicts {
			segs = append(segs, Seg{" conflicts", BAD, false})
		}
		if p.Via != "" {
			segs = append(segs, Seg{" · via " + p.Via, DIM, false})
		}
		tx := cx0 + 3
		for _, sg := range segs {
			room := cx0 + 3 + tw - tx
			if room <= 0 {
				break
			}
			t := trunc(sg.T, room)
			if sg.B {
				sc.Bold(tx, ry, t, sg.C, 0)
			} else {
				sc.Str(tx, ry, t, sg.C, 0)
			}
			tx += rlen(t)
		}
		px := cx0 + 3 + tw + 1
		for _, c := range use {
			v, cf := "", uint32(DIM)
			switch c.key {
			case "author":
				v = p.Author
			case "cmt":
				switch {
				case p.Comments < 0:
					v = "?"
				case p.Comments > 0:
					v, cf = fmt.Sprint(p.Comments), WARN
				default:
					v = "0"
				}
			case "age":
				v = fAge(time.Since(p.Created))
			}
			v = trunc(v, c.w)
			if c.right {
				sc.Str(px+c.w-rlen(v), ry, v, cf, 0)
			} else {
				sc.Str(px, ry, v, cf, 0)
			}
			px += c.w + 1
		}
	}
}
