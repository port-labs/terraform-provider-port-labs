// Command acctestcleanup deletes leftover blueprints from the acceptance test organization.
package main

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strconv"
	"time"

	"github.com/port-labs/terraform-provider-port-labs/v2/internal/consts"
)

// Safety limits. They are constants so that no flag can loosen them.
const (
	acceptanceTestOrgID = "org_zsAzyqkKfH8WWNjt"
	minLeftoverAge      = 3 * time.Hour
)

// leftoverIdentifier matches exactly what utils.GenID returns.
var leftoverIdentifier = regexp.MustCompile(`^t--[0-9a-f]{4}-[0-9a-f]{12}$`)

type options struct {
	listOnly            bool
	maxRemaining        int
	timeBudget          time.Duration
	pollInterval        time.Duration
	entityDeleteTimeout time.Duration
}

func main() {
	os.Exit(run(context.Background(), os.Args[1:], os.Getenv, os.Stdout))
}

func run(ctx context.Context, args []string, getenv func(string) string, out io.Writer) int {
	var opts options
	flags := flag.NewFlagSet("acctestcleanup", flag.ContinueOnError)
	flags.SetOutput(out)
	flags.BoolVar(&opts.listOnly, "list-only", false, "list the leftovers without deleting them")
	flags.IntVar(&opts.maxRemaining, "max-remaining", 20, "fail when more leftovers than this remain")
	flags.DurationVar(&opts.timeBudget, "time-budget", 90*time.Minute, "stop deleting after this time")
	flags.DurationVar(&opts.pollInterval, "poll-interval", 5*time.Second, "time between checks of an entity deletion")
	flags.DurationVar(&opts.entityDeleteTimeout, "entity-delete-timeout", 5*time.Minute, "time to wait for one entity deletion")
	if err := flags.Parse(args); err != nil {
		return 2
	}

	if flags.NArg() > 0 {
		_, _ = fmt.Fprintf(out, "unexpected argument %q\n", flags.Arg(0))
		return 2
	}

	if err := cleanup(ctx, opts, getenv, out); err != nil {
		_, _ = fmt.Fprintf(out, "::error::%s\n", oneLine(err.Error()))
		return 1
	}
	return 0
}

func cleanup(ctx context.Context, opts options, getenv func(string) string, out io.Writer) error {
	start := time.Now()
	clientID, clientSecret := getenv("PORT_CLIENT_ID"), getenv("PORT_CLIENT_SECRET")
	if clientID == "" || clientSecret == "" {
		return errors.New("PORT_CLIENT_ID and PORT_CLIENT_SECRET must be set")
	}
	port, err := newPortAPI(cmp.Or(getenv("PORT_BASE_URL"), consts.DefaultBaseUrl), clientID, clientSecret)
	if err != nil {
		return err
	}
	if err := port.login(ctx); err != nil {
		return err
	}
	orgID, err := port.organizationID(ctx)
	if err != nil {
		return fmt.Errorf("could not read the organization: %w", err)
	}
	if orgID != acceptanceTestOrgID {
		return fmt.Errorf("the credentials do not belong to the acceptance test organization %s", acceptanceTestOrgID)
	}

	before, err := port.blueprints(ctx)
	if err != nil {
		return fmt.Errorf("could not list the blueprints: %w", err)
	}
	leftovers, skipped := selectLeftovers(before, start.Add(-minLeftoverAge))
	rolesBefore := describeRoleCount(ctx, port)

	if opts.listOnly {
		for _, leftover := range leftovers {
			_, _ = fmt.Fprintf(out, "%s created %s\n", leftover.Identifier, leftover.CreatedAt.Format(time.RFC3339))
		}
		_, _ = fmt.Fprintf(out, "Blueprints: %d\n", len(before))
		printSelection(out, leftovers, skipped)
		_, _ = fmt.Fprintf(out, "Roles: %s\n", rolesBefore)
		return nil
	}

	deleteCtx, cancel := context.WithDeadline(ctx, start.Add(opts.timeBudget))
	defer cancel()
	attempted := 0
	reported := map[string]bool{}
	for _, leftover := range leftovers {
		if deleteCtx.Err() != nil {
			_, _ = fmt.Fprintf(out, "Stopped deleting: the time budget of %s ended\n", opts.timeBudget)
			break
		}
		attempted++
		err := port.deleteBlueprint(deleteCtx, leftover.Identifier)
		if hasDependents(err) {
			err = port.deleteBlueprintWithEntities(deleteCtx, leftover.Identifier, opts.pollInterval, opts.entityDeleteTimeout)
		}
		if err != nil {
			reported[leftover.Identifier] = true
			_, _ = fmt.Fprintf(out, "Failed %s: %s\n", leftover.Identifier, err)
			continue
		}
		_, _ = fmt.Fprintf(out, "Deleted %s\n", leftover.Identifier)
	}

	after, err := port.blueprints(ctx)
	if err != nil {
		return fmt.Errorf("could not list the blueprints after the cleanup: %w", err)
	}
	stillThere := map[string]bool{}
	for _, blueprint := range after {
		stillThere[blueprint.Identifier] = true
	}
	deleted, failed, notAttempted := 0, 0, 0
	for i, leftover := range leftovers {
		identifier := leftover.Identifier
		switch {
		case !stillThere[identifier]:
			deleted++
			if reported[identifier] {
				_, _ = fmt.Fprintf(out, "%s is gone, although its deletion reported a failure\n", identifier)
			}
		case i >= attempted:
			notAttempted++
		default:
			failed++
			if !reported[identifier] {
				_, _ = fmt.Fprintf(out, "Failed %s: still listed after its deletion\n", identifier)
			}
		}
	}

	_, _ = fmt.Fprintf(out, "Blueprints: %d before, %d after\n", len(before), len(after))
	printSelection(out, leftovers, skipped)
	_, _ = fmt.Fprintf(out, "Deleted: %d\n", deleted)
	_, _ = fmt.Fprintf(out, "Failed: %d\n", failed)
	_, _ = fmt.Fprintf(out, "Not attempted: %d\n", notAttempted)
	remaining := failed + notAttempted
	_, _ = fmt.Fprintf(out, "Remaining: %d\n", remaining)
	_, _ = fmt.Fprintf(out, "Roles: %s before, %s after\n", rolesBefore, describeRoleCount(ctx, port))
	if remaining > opts.maxRemaining {
		return fmt.Errorf("%d leftover blueprints remain, more than the limit of %d", remaining, opts.maxRemaining)
	}
	if remaining > 0 {
		_, _ = fmt.Fprintf(out, "::warning::%d leftover blueprints remain\n", remaining)
	}
	return nil
}

// selectLeftovers returns the test blueprints created before the cutoff, oldest first,
// and the number of test blueprints that are newer or have no creation date.
func selectLeftovers(blueprints []blueprint, cutoff time.Time) ([]blueprint, int) {
	var leftovers []blueprint
	skipped := 0
	for _, blueprint := range blueprints {
		if !leftoverIdentifier.MatchString(blueprint.Identifier) {
			continue
		}
		if blueprint.CreatedAt == nil || !blueprint.CreatedAt.Before(cutoff) {
			skipped++
			continue
		}
		leftovers = append(leftovers, blueprint)
	}
	slices.SortFunc(leftovers, func(a, b blueprint) int { return a.CreatedAt.Compare(*b.CreatedAt) })
	return leftovers, skipped
}

func describeRoleCount(ctx context.Context, port *portAPI) string {
	count, err := port.roleCount(ctx)
	if err != nil {
		return "unavailable"
	}
	return strconv.Itoa(count)
}

func printSelection(out io.Writer, leftovers []blueprint, skipped int) {
	_, _ = fmt.Fprintf(out, "Leftovers found: %d\n", len(leftovers))
	_, _ = fmt.Fprintf(out, "Skipped: %d (too new or without a creation date)\n", skipped)
}
