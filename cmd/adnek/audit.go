package main

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/adnek-com/adnek/internal/config"
	"github.com/adnek-com/adnek/internal/storage/postgres"
)

// auditCmd: `adnek audit verify [--org N]` walks the audit hash chains (migration 00139) and prints each chain's
// head, or the first break. A break is an error (exit 1).
func auditCmd(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 || args[0] != "verify" { //nolint:gosec // G602 false positive: the length is checked first
		return fmt.Errorf("%w: audit verify [--org N]", errUsage)
	}
	fs := newFlags("audit verify", stderr)
	org := fs.Uint("org", 0, "only this organization's chain (default: every chain, also the instance-level one)")
	if err := parse(fs, args[1:]); err != nil { //nolint:gosec // as above
		return err
	}
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("config: %w", err)
	}
	db, err := postgres.Open(ctx, cfg.PostgresURL)
	if err != nil {
		return err
	}
	defer db.Close()
	orgs := []uint32{uint32(*org)} //nolint:gosec // an org id; out of range finds no chain
	if *org == 0 {
		if orgs, err = db.AuditChainOrgs(ctx); err != nil {
			return err
		}
	}
	if len(orgs) == 0 {
		_, err = fmt.Fprintln(stdout, "no chained audit events yet")
		return err
	}
	broken := false
	for _, o := range orgs {
		st, err := db.VerifyAuditChain(ctx, o)
		if err != nil {
			return err
		}
		name := fmt.Sprintf("org %d", o)
		if o == 0 {
			name = "instance"
		}
		if b := st.Break; b != nil {
			broken = true
			at := ""
			if b.EventID != 0 {
				at = fmt.Sprintf(" (event %d, %s)", b.EventID, b.OccurredAt.UTC().Format("2006-01-02 15:04:05Z"))
			}
			_, err = fmt.Fprintf(stdout, "%s: BROKEN at seq %d%s: %s\n", name, b.Seq, at, b.Reason)
		} else {
			_, err = fmt.Fprintf(stdout, "%s: ok, %d events, head seq %d %x\n", name, st.Events, st.LastSeq, st.Head)
		}
		if err != nil {
			return err
		}
	}
	if broken {
		return errors.New("audit log: hash chain broken")
	}
	return nil
}
