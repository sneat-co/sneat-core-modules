package dal4spaceus

import (
	"context"
	cryptorand "crypto/rand"
	"errors"
	"fmt"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-go-core/coretypes"

	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
)

const spaceModuleItemIDAlphabet = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"

func GenerateNewSpaceModuleItemKey(ctx context.Context, tx dal.ReadwriteTransaction,
	spaceID coretypes.SpaceID, moduleID coretypes.ExtID, collection string, length, maxAttempts int,
) (
	id string, key *record.Key, err error,
) {
	if tx == nil {
		panic("tx nil transaction")
	}
	for i := 0; i < maxAttempts; i++ {
		if id, err = newSpaceModuleItemID(length); err != nil {
			return "", nil, err
		}
		key = dbo4spaceus.NewSpaceModuleItemKey(spaceID, moduleID, collection, id)
		// tx.Exists reports a missing document as (false, nil) — it does NOT
		// return a not-found error (dalgo2firestore clears it). So branch on the
		// returned bool: a non-existent key is the free id we want. The earlier
		// `if err != nil { if record.IsNotFound(err) … }` form never fired (err was
		// always nil) and so always exhausted maxAttempts — breaking every
		// space-module item create (e.g. eventus event → calendarius happening).
		var exists bool
		if exists, err = tx.Exists(ctx, key); err != nil {
			return "", nil, err
		}
		if !exists {
			return id, key, nil
		}
	}
	return "", nil, errors.New("too many attempts to generate a random happening ContactID")
}

// newSpaceModuleItemID uses the operating system's concurrency-safe random
// source. The legacy strongo/random helper wraps a package-global math/rand
// source, which races when separate requests create Space items concurrently.
func newSpaceModuleItemID(length int) (string, error) {
	if length <= 0 {
		return "", fmt.Errorf("space module item ID length must be positive: %d", length)
	}

	id := make([]byte, length)
	randomBytes := make([]byte, length)
	for offset := 0; offset < length; {
		if _, err := cryptorand.Read(randomBytes); err != nil {
			return "", fmt.Errorf("generate space module item ID: %w", err)
		}
		for _, randomByte := range randomBytes {
			// 248 is the largest multiple of 62 that fits in a byte. Rejecting
			// larger values avoids modulo bias while preserving the established
			// alphanumeric ID alphabet.
			if randomByte >= 248 {
				continue
			}
			id[offset] = spaceModuleItemIDAlphabet[int(randomByte)%len(spaceModuleItemIDAlphabet)]
			offset++
			if offset == length {
				break
			}
		}
	}
	return string(id), nil
}
