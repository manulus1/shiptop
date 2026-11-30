package main

import (
	"fmt"
	"os"
	"strings"
)

// azSetup is `shiptop --azdo ORG`: sign in once in a normal terminal (a sign-in window may open),
// show what the panel will show, remember the organization and put the panel into the layout.
func azSetup(arg string) int {
	o, err := parseOrg(arg)
	if err != nil {
		fmt.Fprintln(os.Stderr, "shiptop:", err)
		return 2
	}
	fmt.Println("Azure DevOps:", o.Base)
	s := &azSession{org: o, skip: map[string]bool{}}
	prs, err := s.fetchOrg(true, func(m string) { fmt.Println("  " + m) })
	if err != nil {
		fmt.Println()
		fmt.Println("could not read your pull requests:", err)
		fmt.Println()
		fmt.Println("shiptop signs in with the first of these that works:")
		fmt.Println("  · AZURE_DEVOPS_EXT_PAT  a personal access token (scope Code: Read)")
		fmt.Println("  · the Azure CLI         az login  (with the tenant your organization belongs to)")
		fmt.Println("  · Git Credential Manager  clone or fetch a repository of the organization once")
		return 1
	}
	direct, viaTeam := 0, 0
	for _, p := range prs {
		if p.Via == "" {
			direct++
		} else {
			viaTeam++
		}
	}
	fmt.Printf("signed in as %s (%s)\n", s.meName, s.auth.source)
	if len(s.teams) > 0 {
		var names []string
		for i, t := range s.teams {
			if i == 8 {
				names = append(names, fmt.Sprintf("+%d more", len(s.teams)-8))
				break
			}
			names = append(names, t.Name)
		}
		fmt.Println("your teams:", strings.Join(names, ", "))
	}
	fmt.Printf("%d pull requests wait for your review (%d with you as reviewer, %d through your teams)\n", len(prs), direct, viaTeam)
	if s.auth.source == "Git Credential Manager" {
		gitApprove(o, s.auth) // as git does after a successful fetch: the helper keeps the credential
	}

	loadSettings()
	have := false
	for _, n := range cfg.Azdo {
		if p, err := parseOrg(n); err == nil && p.Base == o.Base {
			have = true
		}
	}
	if !have {
		saved := o.Name // dev.azure.com organizations by name, old *.visualstudio.com ones by address
		if o.Path == "" {
			saved = o.Base
		}
		cfg.Azdo = append(cfg.Azdo, saved)
	}
	if err := saveSettings(); err != nil {
		fmt.Fprintln(os.Stderr, "shiptop: could not save the setting:", err)
		return 1
	}
	path, _ := settingsPath()
	fmt.Println("saved in", path)

	root, note := loadLayout()
	switch {
	case note != "":
		fmt.Println(note)
	case root == nil:
		fmt.Println("the pull requests panel now shows under the process list (press l in shiptop to move it)")
	case hasPanel(root, "prs"):
		fmt.Println("your layout already has the pull requests panel")
	default:
		leaf, _ := findLeaf(root, "proc")
		if leaf == nil {
			leaf = leavesOf(root)[0]
		}
		splitLeaf(leaf, "prs", "bottom", .4)
		if _, err := saveLayout(root); err != nil {
			fmt.Fprintln(os.Stderr, "shiptop: could not add the panel to your layout:", err)
			return 1
		}
		fmt.Println("added the pull requests panel to your layout under", leaf.A.Panel, "(press l in shiptop to move it)")
	}
	return 0
}

// azOff is `shiptop --azdo-off`.
func azOff() int {
	loadSettings()
	cfg.Azdo = nil
	if err := saveSettings(); err != nil {
		fmt.Fprintln(os.Stderr, "shiptop:", err)
		return 1
	}
	fmt.Println("shiptop no longer reads pull requests from Azure DevOps")
	return 0
}
