// Copyright 2026 Sneat.app

package dbo4aicloud

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"math"
	"time"
)

const FreeSettingsAuditVersion = 1
const FreeSettingsAuditCollection = "freeSettingsAudits"

// FreeSettingsAmounts is a value snapshot, never a reference to live counters.
type FreeSettingsAmounts struct {
	FirstMicroEUR  int64 `json:"firstMicroEUR" firestore:"firstMicroEUR"`
	LaterMicroEUR  int64 `json:"laterMicroEUR" firestore:"laterMicroEUR"`
	GlobalMicroEUR int64 `json:"globalMicroEUR" firestore:"globalMicroEUR"`
}

// IntegrityDigest covers the complete persisted result, including previous
// values and the trusted timestamp. Length-prefixed scalar encoding has no
// JSON timestamp error path and is separate from the request digest.
func (v FreeSettingsAuditDbo) IntegrityDigest() string {
	h := sha256.New()
	putString := func(s string) {
		var size [8]byte
		binary.BigEndian.PutUint64(size[:], uint64(len(s)))
		_, _ = h.Write(size[:])
		_, _ = h.Write([]byte(s))
	}
	putInt := func(n int64) {
		var value [8]byte
		binary.BigEndian.PutUint64(value[:], uint64(n))
		_, _ = h.Write(value[:])
	}
	putInt(int64(v.V))
	putString(v.OperationID)
	putString(v.Intent)
	putString(v.Mode)
	putString(v.Product)
	putString(v.ActorID)
	putString(v.At.UTC().Format(time.RFC3339Nano))
	putInt(v.ExpectedRevision)
	putInt(v.CommittedRevision)
	putInt(v.Previous.FirstMicroEUR)
	putInt(v.Previous.LaterMicroEUR)
	putInt(v.Previous.GlobalMicroEUR)
	putInt(v.Next.FirstMicroEUR)
	putInt(v.Next.LaterMicroEUR)
	putInt(v.Next.GlobalMicroEUR)
	putString(v.Digest)
	return hex.EncodeToString(h.Sum(nil))
}

func (v FreeSettingsAmounts) Valid() bool {
	return v.FirstMicroEUR >= 0 && v.LaterMicroEUR >= 0 && v.GlobalMicroEUR >= 0
}

// FreeSettingsAuditDbo is an immutable replay record below a private settings document.
type FreeSettingsAuditDbo struct {
	V                 int                 `json:"v" firestore:"v"`
	OperationID       string              `json:"operationId" firestore:"operationId"`
	Intent            string              `json:"intent" firestore:"intent"`
	Mode              string              `json:"mode" firestore:"mode"`
	Product           string              `json:"product" firestore:"product"`
	ActorID           string              `json:"actorId" firestore:"actorId"`
	At                time.Time           `json:"at" firestore:"at"`
	ExpectedRevision  int64               `json:"expectedRevision" firestore:"expectedRevision"`
	CommittedRevision int64               `json:"committedRevision" firestore:"committedRevision"`
	Previous          FreeSettingsAmounts `json:"previous" firestore:"previous"`
	Next              FreeSettingsAmounts `json:"next" firestore:"next"`
	Digest            string              `json:"digest" firestore:"digest"`
	RecordDigest      string              `json:"recordDigest" firestore:"recordDigest"`
}

func (v *FreeSettingsAuditDbo) Validate() error {
	if v == nil || v.V != FreeSettingsAuditVersion || v.OperationID == "" ||
		(v.Intent != "create" && v.Intent != "update") ||
		(v.Mode != "test" && v.Mode != "live") || v.Product == "" || v.ActorID == "" ||
		v.At.IsZero() || v.At.Year() < 1 || v.At.Year() > 9999 || v.At.Location() != time.UTC || v.At.Nanosecond()%1000 != 0 ||
		v.ExpectedRevision < 0 || v.ExpectedRevision == math.MaxInt64 || v.CommittedRevision != v.ExpectedRevision+1 ||
		!v.Previous.Valid() || !v.Next.Valid() || len(v.Digest) != 64 || len(v.RecordDigest) != 64 {
		return errors.New("invalid Free settings audit")
	}
	if v.Intent == "create" && (v.ExpectedRevision != 0 || v.Previous != (FreeSettingsAmounts{})) {
		return errors.New("invalid Free settings creation audit")
	}
	if v.Intent == "update" && v.ExpectedRevision == 0 {
		return errors.New("invalid Free settings update audit")
	}
	return nil
}
