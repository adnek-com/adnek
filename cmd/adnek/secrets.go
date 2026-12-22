package main

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/adnek-com/adnek/internal/config"
	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/storage/postgres"
)

// secretsCmd: `adnek secrets rotate` re-seals every stored secret (TOTP, SSO, channel URLs and secrets, data export
// keys) with ADNEK_SECRET_KEY, opening old values with ADNEK_SECRET_KEY_PREVIOUS (docs/configuration.md "Rotating the
// secret key").
func secretsCmd(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 || args[0] != "rotate" { //nolint:gosec // G602 false positive: the length is checked first
		return fmt.Errorf("%w: secrets rotate", errUsage)
	}
	if err := parse(newFlags("secrets rotate", stderr), args[1:]); err != nil { //nolint:gosec // as above
		return err
	}
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("config: %w", err)
	}
	key, err := cfg.Key()
	if err != nil {
		return err
	}
	if key == nil {
		return errors.New("ADNEK_SECRET_KEY must be set to the new key")
	}
	prev, err := cfg.PreviousKey()
	if err != nil {
		return err
	}
	sealer, err := iam.NewSealer(key, prev)
	if err != nil {
		return err
	}
	db, err := postgres.Open(ctx, cfg.PostgresURL)
	if err != nil {
		return err
	}
	defer db.Close()
	n, err := db.ResealSecrets(ctx, func(v []byte, binding string) ([]byte, bool, error) {
		if sealer.Current(v) {
			return nil, false, nil
		}
		pt, err := sealer.Open(v, binding)
		if err != nil {
			return nil, false, err
		}
		out, err := sealer.Seal(pt, binding) // v1 and v2 values become v3, bound to their row
		return out, true, err
	})
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(stdout, "re-sealed %d secrets with the current key; ADNEK_SECRET_KEY_PREVIOUS can be removed\n", n)
	return err
}
