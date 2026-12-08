//go:build unix

package doctor

import (
	"context"
	"fmt"

	"github.com/1xxalexx1/bearcub/internal/conductor"
)

// conductorChecks reports the conductor configuration: whether the user and
// project files parse and merge, whether every configured harness is an
// installed or configured agent, and whether the adapters can pass the model
// each entry sets (a harness with no known model flag is a warning, not a
// failure: the entry still runs on the harness's own default).
func conductorChecks(ctx context.Context, env Env) []Check {
	g := groupConductor
	if env.Paths.ConductorUser == "" && env.Paths.ConductorProject == "" {
		return []Check{check(g, "config", Info, "skipped: no home directory", "")}
	}
	userData, userPresent, err := readOptional(env, env.Paths.ConductorUser)
	if err != nil {
		return []Check{check(g, "config", Warn, "cannot read: "+err.Error(), "check the file permissions")}
	}
	projData, projPresent, err := readOptional(env, env.Paths.ConductorProject)
	if err != nil {
		return []Check{check(g, "config", Warn, "cannot read: "+err.Error(), "check the file permissions")}
	}
	if !userPresent && !projPresent {
		return []Check{check(g, "config", Info, "not present: no roles configured",
			"optional; run `bearcub conductor setup`")}
	}
	userCfg, err := conductor.Parse(string(userData))
	if err != nil {
		return []Check{check(g, "config", Fail, err.Error(),
			"fix the user file, or run `bearcub conductor setup` to write a fresh one")}
	}
	projCfg, err := conductor.Parse(string(projData))
	if err != nil {
		return []Check{check(g, "config", Fail, err.Error(),
			"fix the project file (<project>/.bearcub/conductor.toml)")}
	}
	cfg := conductor.Merge(userCfg, projCfg).Effective()
	entries := cfg.AllEntries()
	if len(entries) == 0 {
		return []Check{check(g, "config", Info, "parses; no roles configured",
			"run `bearcub conductor setup` to fill the roles")}
	}
	out := []Check{check(g, "config", OK, "parses (roles, adapters)", "")}

	known, missing := conductorHarnesses(ctx, env)
	seen := map[string]bool{}
	var harnessRows, adapterRows []Check
	for _, e := range entries {
		if seen[e.Harness] {
			continue
		}
		seen[e.Harness] = true
		switch {
		case !known[e.Harness]:
			harnessRows = append(harnessRows, check(g, "harness "+e.Harness, Fail,
				"unknown harness: not an installed or configured agent",
				"fix the harness name in conductor.toml, or add the agent to config.toml [[agent]]"))
		case missing[e.Harness]:
			harnessRows = append(harnessRows, check(g, "harness "+e.Harness, Warn,
				"not installed (a step using it cannot start and falls through to the next entry)",
				"install it, or move it after an installed entry"))
		}
		if !conductor.HasOneShot(cfg.Adapters, e.Harness) {
			adapterRows = append(adapterRows, check(g, "harness "+e.Harness, Warn,
				"no one-shot mode known: `conductor run` refuses this harness",
				"set [adapters."+e.Harness+"] oneshot_args in conductor.toml"))
			continue
		}
		if e.Model != "" && !conductor.HasModelFlag(cfg.Adapters, e.Harness) {
			adapterRows = append(adapterRows, check(g, "harness "+e.Harness, Warn,
				fmt.Sprintf("model %q is ignored: no model flag known", e.Model),
				"set [adapters."+e.Harness+"] model_args in conductor.toml"))
		}
	}
	if len(harnessRows) == 0 {
		out = append(out, check(g, "harnesses", OK, fmt.Sprintf("%d distinct harnesses, all installed", len(seen)), ""))
	}
	out = append(out, harnessRows...)
	out = append(out, adapterRows...)
	return out
}

// conductorHarnesses lists the agent names a conductor entry may name (every
// built-in, installed or not, plus the custom [[agent]] names) and the ones
// whose binary is missing. It reuses the Env's detector, so a fake Env fakes
// this too.
func conductorHarnesses(ctx context.Context, env Env) (known, missing map[string]bool) {
	known = map[string]bool{}
	missing = map[string]bool{}
	results := env.Detector.Detect(ctx)
	for i, s := range env.Detector.Specs {
		if i >= len(results) {
			break
		}
		known[s.Name] = true
		if !results[i].Found {
			missing[s.Name] = true
		}
	}
	return known, missing
}
