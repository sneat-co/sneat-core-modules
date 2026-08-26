// Command backfill-personal-space-type rewrites legacy home spaces from
// type "private" to type "personal" — in both the `spaces` collection and
// the embedded `spaces` map inside each `users` document — using
// migrations.BackfillLegacyPrivateSpaceType (sneat-core-modules/migrations).
//
// Background: before sneat-go-core commit 5ac2750 (2026-07-17, "delete
// SpaceTypePrivate — personal space is SpaceTypePersonal"),
// facade4auth.createDefaultUserSpacesTx created every user's home space with
// type "private" and an empty title. That type value is no longer
// coretypes.IsValidSpaceType, so every such record now fails its own
// dbo4spaceus.SpaceBrief.Validate(), and coretypes.NewSpaceRef panics on it
// outright. Confirmed live: POST /v0/users/set_user_country 500s with
// "space with type private is required to have a title".
//
// This is host COMPOSITION only — the repair logic lives in
// sneat-core-modules/migrations, and this command just supplies it a
// Firestore dal.DB and prints the result. Sibling in spirit to
// sneat-go/cmd/trackus-repair, but kept inside sneat-core-modules itself:
// sneat-go is wire-and-configure only for the HOST composition, and this
// migration belongs to the module that owns the data (spaceus/userus), not
// to the host.
//
// DRY RUN BY DEFAULT, at two layers: migrations.Options{}'s zero value is
// already a dry run (see that package's doc comment for why), and this
// command's own DRY_RUN environment variable defaults to true as well — it
// must be explicitly set to "false" or "0" to write anything. The dry run
// makes every decision a real run makes; only the persisted write is
// skipped, so its report is the real run's plan, not an approximation of
// it.
//
//	# assess only (default)
//	GCLOUD_PROJECT_ID=sneat-eur3-1 go run ./cmd/backfill-personal-space-type
//
//	# actually rewrite
//	DRY_RUN=false GCLOUD_PROJECT_ID=sneat-eur3-1 go run ./cmd/backfill-personal-space-type
//
// Credentials come from Application Default Credentials, so it runs
// unchanged under a GitHub Actions workload-identity step or a local
// `gcloud auth application-default login`.
package main

import (
	"context"
	"fmt"
	"os"
	"strings"

	"cloud.google.com/go/firestore"
	"github.com/dal-go/dalgo2firestore"
	"github.com/sneat-co/sneat-core-modules/migrations"
)

func main() {
	if err := run(context.Background()); err != nil {
		fmt.Fprintf(os.Stderr, "backfill-personal-space-type: %v\n", err)
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	projectID := os.Getenv("GCLOUD_PROJECT_ID")
	if projectID == "" {
		return fmt.Errorf("GCLOUD_PROJECT_ID is required")
	}
	apply := isApply(os.Getenv("DRY_RUN"))

	client, err := firestore.NewClient(ctx, projectID)
	if err != nil {
		return fmt.Errorf("failed to connect to Firestore project %s: %w", projectID, err)
	}
	defer func() { _ = client.Close() }()

	mode := "DRY RUN — nothing will be written"
	if apply {
		mode = "LIVE — rewritten records WILL be written"
	}
	fmt.Printf("project: %s\nmode:    %s\n\n", projectID, mode)

	db := dalgo2firestore.NewDatabase("sneat", client)

	result, err := migrations.BackfillLegacyPrivateSpaceType(ctx, db, migrations.Options{Apply: apply})

	// Print whatever was determined before any error: a partial result is
	// the most useful thing to have when a run stops early.
	verb := "rewritten"
	if !apply {
		verb = "would rewrite"
	}

	fmt.Printf("spaces collection:\n")
	fmt.Printf("  matched (type == \"private\"): %d\n", result.MatchedSpaces)
	fmt.Printf("  %s: %d\n", verb, len(result.ChangedSpaceIDs))
	for _, id := range result.ChangedSpaceIDs {
		fmt.Printf("    - %s\n", id)
	}
	if len(result.SkippedSpaces) > 0 {
		fmt.Printf("  skipped (needs a human decision): %d\n", len(result.SkippedSpaces))
		for _, s := range result.SkippedSpaces {
			fmt.Printf("    - %s: %s\n", s.ID, s.Reason)
		}
	}

	fmt.Printf("\nusers.spaces map:\n")
	fmt.Printf("  users scanned: %d\n", result.ScannedUsers)
	fmt.Printf("  matched entries (type == \"private\"): %d\n", result.MatchedUserSpaces)
	fmt.Printf("  %s: %d\n", verb, len(result.ChangedUserSpaceIDs))
	for _, id := range result.ChangedUserSpaceIDs {
		fmt.Printf("    - %s\n", id)
	}
	if len(result.SkippedUserSpaces) > 0 {
		fmt.Printf("  skipped (needs a human decision): %d\n", len(result.SkippedUserSpaces))
		for _, s := range result.SkippedUserSpaces {
			fmt.Printf("    - %s: %s\n", s.ID, s.Reason)
		}
	}

	if err != nil {
		return err
	}
	if !apply && (len(result.ChangedSpaceIDs) > 0 || len(result.ChangedUserSpaceIDs) > 0) {
		fmt.Printf("\nNothing was written. Re-run with DRY_RUN=false to apply.\n")
	}
	if len(result.ChangedSpaceIDs) == 0 && len(result.ChangedUserSpaceIDs) == 0 &&
		len(result.SkippedSpaces) == 0 && len(result.SkippedUserSpaces) == 0 {
		fmt.Printf("\nNothing to do — no legacy \"private\"-typed records found.\n")
	}
	return nil
}

// isApply defaults to FALSE (dry run) for anything other than an explicit
// opt-out of DRY_RUN, so a typo or an unset variable can never turn into a
// production write.
func isApply(dryRunEnv string) bool {
	switch strings.ToLower(strings.TrimSpace(dryRunEnv)) {
	case "false", "0", "no":
		return true
	default:
		return false
	}
}
