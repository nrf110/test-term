package cargo

import (
	"context"
	"fmt"
	"strings"
)

// Cargo forwards rustdoc test arguments through a whitespace-splitting
// interface. A displayed doctest name is therefore not a single exact filter.
// Find a whitespace-free substring and skip patterns that isolate the test,
// then check the native list with those same filters before executing anything.
func docFilters(ctx context.Context, dir string, run invocation) ([]string, error) {
	names := sortedNames(run.tests)
	var best []string
	for _, token := range strings.Fields(run.name) {
		var skips []string
		seen := make(map[string]bool)
		possible := true
		for _, name := range names {
			if name == run.name || !strings.Contains(name, token) {
				continue
			}
			var skip string
			for _, field := range strings.Fields(name) {
				if !strings.Contains(run.name, field) && len(field) > len(skip) {
					skip = field
				}
			}
			if skip == "" {
				possible = false
				break
			}
			if !seen[skip] {
				skips = append(skips, "--skip="+skip)
				seen[skip] = true
			}
		}
		if possible && (best == nil || len(skips)+2 < len(best)) {
			best = append(skips, "--", token)
		}
	}
	if best != nil {
		listed, err := listTarget(ctx, dir, run.target, best)
		if err != nil {
			return nil, err
		}
		if _, ok := listed[run.name]; ok && len(listed) == 1 {
			return best, nil
		}
	}
	return nil, fmt.Errorf("rustdoc cannot uniquely select %q; select the complete documentation test target instead", run.name)
}
