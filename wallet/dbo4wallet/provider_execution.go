package dbo4wallet

import "time"

const (
	ProviderWalletOutflow             = "outflow"
	ProviderWalletFullReturn          = "full_return"
	ProviderWalletBankTranche         = "bank_tranche"
	ProviderWalletAbsorption          = "absorption"
	ProviderWalletDeferred            = "deferred"
	ProviderWalletApplied             = "applied"
	ProviderReturnOperation           = "provider-return"
	ProviderReturnCorrectionOperation = "provider-return-correction"
)

// ProviderWalletSource binds native execution to one original financial outflow.
// Paymentus acquires/validates provider lifecycle and these canonical identities;
// Core checks the persisted original row and never interprets provider status.
type ProviderWalletSource struct {
	CustomerID       string `json:"customerID" firestore:"customerID"`
	Currency         string `json:"currency" firestore:"currency"`
	OutflowKey       string `json:"outflowKey" firestore:"outflowKey"`
	OutflowRef       string `json:"outflowRef" firestore:"outflowRef"`
	OutflowOperation string `json:"outflowOperation" firestore:"outflowOperation"`
	Amount           int    `json:"amount" firestore:"amount"`
	FullReturnKey    string `json:"fullReturnKey" firestore:"fullReturnKey"`
	CorrectionKey    string `json:"correctionKey" firestore:"correctionKey"`
}

// ProviderWalletState is a bounded native lock/conservation record. It embeds no
// event history. Legal bank tranches have individually keyed event records.
type ProviderWalletState struct {
	Source               ProviderWalletSource `json:"source" firestore:"source"`
	OutflowTransactionID string               `json:"outflowTransactionID,omitempty" firestore:"outflowTransactionID,omitempty"`
	AbsorptionKey        string               `json:"absorptionKey,omitempty" firestore:"absorptionKey,omitempty"`
	Returned             int                  `json:"returned" firestore:"returned"`
	ClawedBack           int                  `json:"clawedBack" firestore:"clawedBack"`
	PendingFullReturnKey string               `json:"pendingFullReturnKey,omitempty" firestore:"pendingFullReturnKey,omitempty"`
}

// ProviderWalletEvent records exact native/projection evidence for one financial
// event. Evidence is Paymentus-owned canonical per-event data, not authority.
// DeferredEvidence is retained when the later matching outflow applies a return.
type ProviderWalletEvent struct {
	Source            ProviderWalletSource `json:"source" firestore:"source"`
	Action            string               `json:"action" firestore:"action"`
	Key               string               `json:"key" firestore:"key"`
	TargetReturned    int                  `json:"targetReturned" firestore:"targetReturned"`
	Status            string               `json:"status" firestore:"status"`
	AliasOf           string               `json:"aliasOf,omitempty" firestore:"aliasOf,omitempty"`
	OutflowRowID      string               `json:"outflowRowID,omitempty" firestore:"outflowRowID,omitempty"`
	ReturnRowID       string               `json:"returnRowID,omitempty" firestore:"returnRowID,omitempty"`
	CorrectionRowID   string               `json:"correctionRowID,omitempty" firestore:"correctionRowID,omitempty"`
	AbsorptionRowID   string               `json:"absorptionRowID,omitempty" firestore:"absorptionRowID,omitempty"`
	ReturnKey         string               `json:"returnKey,omitempty" firestore:"returnKey,omitempty"`
	CorrectionMoveKey string               `json:"correctionMoveKey,omitempty" firestore:"correctionMoveKey,omitempty"`
	Amount            int                  `json:"amount" firestore:"amount"`
	Clawback          int                  `json:"clawback" firestore:"clawback"`
	BeforeReturned    int                  `json:"beforeReturned" firestore:"beforeReturned"`
	AfterReturned     int                  `json:"afterReturned" firestore:"afterReturned"`
	Evidence          []byte               `json:"evidence" firestore:"evidence"`
	DeferredEvidence  []byte               `json:"deferredEvidence,omitempty" firestore:"deferredEvidence,omitempty"`
	CreatedAt         time.Time            `json:"createdAt" firestore:"createdAt"`
	AppliedAt         time.Time            `json:"appliedAt,omitempty" firestore:"appliedAt,omitempty"`
}
