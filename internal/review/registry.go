package review

import (
	"fmt"
	"sort"
	"strings"
)

// Registry is every check by name, in the order the pipeline runs them:
// cheap and fundamental first, slow last.
func Registry(minCoverage float64) []Check {
	return []Check{
		Build(),
		ModTidy(),
		Gofmt(),
		Vet(),
		Staticcheck(),
		Lint(),
		Secrets(),
		Gosec(),
		Govulncheck(),
		Tests(minCoverage),
		TaggedSuite("slt", "service-level tests (slt/) with mock claude and codex CLIs", "slt", "service-level test", High, "./slt/..."),
		TaggedSuite("e2e", "end-to-end tests (e2e/) drive the built sb binary with the fake agent", "e2e", "end-to-end test", High, "./e2e/..."),
		Probes(),
		Fuzz(),
	}
}

// Profiles name common sets of checks.
var Profiles = map[string][]string{
	// fast skips the slow suites; good as a pre-push hook.
	"fast": {"build", "mod-tidy", "gofmt", "vet", "staticcheck", "secrets", "gosec", "tests"},
	// security is everything that looks for holes.
	"security": {"secrets", "gosec", "govulncheck", "probes", "fuzz"},
	// ci is what the review workflow runs; lint and the tagged suites have
	// their own CI jobs, so they are left out here.
	"ci": {"build", "mod-tidy", "gofmt", "vet", "staticcheck", "secrets", "gosec", "govulncheck", "tests", "probes", "fuzz"},
}

// Select picks checks by a comma list of names and profiles ("all" for
// every one), minus skip.
func Select(all []Check, want, skip string) ([]Check, error) {
	byName := map[string]Check{}
	var names []string
	for _, c := range all {
		byName[c.Name()] = c
		names = append(names, c.Name())
	}
	chosen := map[string]bool{}
	for _, w := range splitList(want) {
		switch {
		case w == "all":
			for _, n := range names {
				chosen[n] = true
			}
		case Profiles[w] != nil:
			for _, n := range Profiles[w] {
				chosen[n] = true
			}
		case byName[w] != nil:
			chosen[w] = true
		default:
			return nil, fmt.Errorf("unknown check or profile %q (checks: %s; profiles: %s)", w, strings.Join(names, ", "), profileNames())
		}
	}
	for _, s := range splitList(skip) {
		if byName[s] == nil {
			return nil, fmt.Errorf("unknown check %q in --skip", s)
		}
		delete(chosen, s)
	}
	var out []Check
	for _, c := range all { // keep pipeline order
		if chosen[c.Name()] {
			out = append(out, c)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no checks selected")
	}
	return out, nil
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func profileNames() string {
	var ps []string
	for p := range Profiles {
		ps = append(ps, p)
	}
	sort.Strings(ps)
	return strings.Join(ps, ", ")
}
