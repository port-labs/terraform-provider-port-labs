package main

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
)

// selection is the leftovers of one resource type, and what happened to them.
type selection struct {
	resourceType
	before    int
	leftovers []resource
	skipped   int
	attempted int
	reported  map[string]bool
}

type result struct {
	deleted, failed, notAttempted int
}

// selectLeftovers selects the test resources created before the cutoff, and counts the ones
// that are newer or have no creation date.
func selectLeftovers(resourceType resourceType, resources []resource, cutoff time.Time) *selection {
	selected := &selection{resourceType: resourceType, before: len(resources), reported: map[string]bool{}}
	for _, resource := range resources {
		if !leftoverIdentifier.MatchString(resource.identifier) {
			continue
		}
		if resource.createdAt == nil || !resource.createdAt.Before(cutoff) {
			selected.skipped++
			continue
		}
		selected.leftovers = append(selected.leftovers, resource)
	}
	slices.SortFunc(selected.leftovers, func(a, b resource) int { return a.createdAt.Compare(*b.createdAt) })
	if resourceType.newestFirst {
		slices.Reverse(selected.leftovers)
	}
	return selected
}

func (s *selection) title() string {
	return strings.ToUpper(s.name[:1]) + s.name[1:] + "s"
}

func (s *selection) deleteLeftovers(ctx context.Context, out io.Writer) {
	for _, leftover := range s.leftovers {
		if ctx.Err() != nil {
			return
		}
		s.attempted++
		if err := s.delete(ctx, leftover.identifier); err != nil {
			s.reported[leftover.identifier] = true
			_, _ = fmt.Fprintf(out, "Failed %s %s: %s\n", s.name, leftover.identifier, err)
			continue
		}
		_, _ = fmt.Fprintf(out, "Deleted %s %s\n", s.name, leftover.identifier)
	}
}

// compare decides the result from the resources that still exist after the cleanup.
func (s *selection) compare(after []resource, out io.Writer) result {
	stillThere := map[string]bool{}
	for _, resource := range after {
		stillThere[resource.identifier] = true
	}
	var result result
	for i, leftover := range s.leftovers {
		identifier := leftover.identifier
		switch {
		case !stillThere[identifier]:
			result.deleted++
			if s.reported[identifier] {
				_, _ = fmt.Fprintf(out, "%s %s is gone, although its deletion reported a failure\n", s.name, identifier)
			}
		case i >= s.attempted:
			result.notAttempted++
		default:
			result.failed++
			if !s.reported[identifier] {
				_, _ = fmt.Fprintf(out, "Failed %s %s: still listed after its deletion\n", s.name, identifier)
			}
		}
	}
	return result
}
