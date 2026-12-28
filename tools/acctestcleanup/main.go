// Command acctestcleanup deletes leftover test resources from the acceptance test organization.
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
	"strconv"
	"strings"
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

	rolesBefore := describeRoleCount(ctx, port)
	deleteCtx, cancel := context.WithDeadline(ctx, start.Add(opts.timeBudget))
	defer cancel()
	var selections []*selection
	var problems []string
	found, skipped := 0, 0
	for _, resourceType := range port.resourceTypes(opts) {
		before, err := resourceType.list(ctx)
		if err != nil {
			problems = append(problems, fmt.Sprintf("could not list the %ss: %s", resourceType.name, err))
			continue
		}
		selected := selectLeftovers(resourceType, before, start.Add(-minLeftoverAge))
		selections = append(selections, selected)
		found += len(selected.leftovers)
		skipped += selected.skipped
		if opts.listOnly {
			for _, leftover := range selected.leftovers {
				_, _ = fmt.Fprintf(out, "%s %s created %s\n", resourceType.name, leftover.identifier, leftover.createdAt.Format(time.RFC3339))
			}
			continue
		}
		selected.deleteLeftovers(deleteCtx, out)
	}

	if opts.listOnly {
		for _, selected := range selections {
			_, _ = fmt.Fprintf(out, "%s: %d\n", selected.title(), selected.before)
		}
		printSelection(out, found, skipped)
		_, _ = fmt.Fprintf(out, "Roles: %s\n", rolesBefore)
		return joinProblems(problems)
	}

	deleted, failed, notAttempted := 0, 0, 0
	for _, selected := range selections {
		after, err := selected.list(ctx)
		if err != nil {
			problems = append(problems, fmt.Sprintf("could not list the %ss after the cleanup: %s", selected.name, err))
			continue
		}
		_, _ = fmt.Fprintf(out, "%s: %d before, %d after\n", selected.title(), selected.before, len(after))
		result := selected.compare(after, out)
		deleted += result.deleted
		failed += result.failed
		notAttempted += result.notAttempted
	}

	if notAttempted > 0 {
		_, _ = fmt.Fprintf(out, "Stopped deleting: the time budget of %s ended\n", opts.timeBudget)
	}
	printSelection(out, found, skipped)
	_, _ = fmt.Fprintf(out, "Deleted: %d\n", deleted)
	_, _ = fmt.Fprintf(out, "Failed: %d\n", failed)
	_, _ = fmt.Fprintf(out, "Not attempted: %d\n", notAttempted)
	remaining := failed + notAttempted
	_, _ = fmt.Fprintf(out, "Remaining: %d\n", remaining)
	_, _ = fmt.Fprintf(out, "Roles: %s before, %s after\n", rolesBefore, describeRoleCount(ctx, port))
	if remaining > opts.maxRemaining {
		problems = append(problems, fmt.Sprintf("%d leftovers remain, more than the limit of %d", remaining, opts.maxRemaining))
	} else if remaining > 0 {
		_, _ = fmt.Fprintf(out, "::warning::%d leftovers remain\n", remaining)
	}
	return joinProblems(problems)
}

func joinProblems(problems []string) error {
	if len(problems) == 0 {
		return nil
	}
	return errors.New(strings.Join(problems, "; "))
}

func describeRoleCount(ctx context.Context, port *portAPI) string {
	count, err := port.roleCount(ctx)
	if err != nil {
		return "unavailable"
	}
	return strconv.Itoa(count)
}

func printSelection(out io.Writer, found, skipped int) {
	_, _ = fmt.Fprintf(out, "Leftovers found: %d\n", found)
	_, _ = fmt.Fprintf(out, "Skipped: %d (too new or without a creation date)\n", skipped)
}
