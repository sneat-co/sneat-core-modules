// Copyright 2026 Sneat.co

package accountguard

import (
	"errors"
	"os"
	"os/exec"
	"sync"
	"testing"

	"github.com/sneat-co/sneat-go-core/sneatauth"
)

func TestHolder_Unconfigured(t *testing.T) {
	h := NewHolder()

	if p := h.Policy(); p != nil {
		t.Fatalf("expected nil policy, got %v", p)
	}

	// Legacy behavior preserved: any UID check returns nil
	if err := h.CheckUID("some-user"); err != nil {
		t.Fatalf("expected nil on unconfigured CheckUID, got %v", err)
	}
	if err := h.CheckUID(""); err != nil {
		t.Fatalf("expected nil on unconfigured CheckUID with empty string, got %v", err)
	}

	// Required UID check still enforces non-empty
	if err := h.CheckRequiredUID(""); !errors.Is(err, sneatauth.ErrInvalidExternalUID) {
		t.Fatalf("expected ErrInvalidExternalUID on empty required UID, got %v", err)
	}
	if err := h.CheckRequiredUID("   "); !errors.Is(err, sneatauth.ErrInvalidExternalUID) {
		t.Fatalf("expected ErrInvalidExternalUID on whitespace required UID, got %v", err)
	}
	if err := h.CheckRequiredUID("valid-user"); err != nil {
		t.Fatalf("expected nil on valid required UID, got %v", err)
	}
}

func TestHolder_InstallValidation(t *testing.T) {
	h := NewHolder()

	// Explicit nil installation fails
	if err := h.Install(nil); !errors.Is(err, sneatauth.ErrInvalidExternalAuthConfig) {
		t.Fatalf("expected ErrInvalidExternalAuthConfig on nil install, got %v", err)
	}
	if h.Policy() != nil {
		t.Fatalf("expected policy to remain nil after failed install")
	}

	// Zero-value struct installation fails
	zeroPolicy := &sneatauth.ReservedExternalUIDPolicy{}
	if err := h.Install(zeroPolicy); !errors.Is(err, sneatauth.ErrInvalidExternalAuthConfig) {
		t.Fatalf("expected ErrInvalidExternalAuthConfig on zero policy install, got %v", err)
	}
	if h.Policy() != nil {
		t.Fatalf("expected policy to remain nil after zero policy install")
	}
}

func TestHolder_InstallAndIdempotency(t *testing.T) {
	h := NewHolder()

	p1, err := sneatauth.NewReservedExternalUIDPolicy([]string{"system", "admin", "root"})
	if err != nil {
		t.Fatalf("failed to create policy: %v", err)
	}

	// Successful installation
	if err := h.Install(p1); err != nil {
		t.Fatalf("expected successful install, got %v", err)
	}
	if h.Policy() != p1 {
		t.Fatalf("expected policy %p, got %p", p1, h.Policy())
	}

	// Idempotent same-pointer install
	if err := h.Install(p1); err != nil {
		t.Fatalf("expected idempotent re-install to succeed, got %v", err)
	}

	// Different-pointer installation fails and cannot replace
	p2, err := sneatauth.NewReservedExternalUIDPolicy([]string{"system"})
	if err != nil {
		t.Fatalf("failed to create second policy: %v", err)
	}
	if err := h.Install(p2); !errors.Is(err, sneatauth.ErrInvalidExternalAuthConfig) {
		t.Fatalf("expected ErrInvalidExternalAuthConfig on different pointer install, got %v", err)
	}
	if h.Policy() != p1 {
		t.Fatalf("expected policy to stay p1 (%p), got %p", p1, h.Policy())
	}

	// Cannot clear with nil after installation
	if err := h.Install(nil); !errors.Is(err, sneatauth.ErrInvalidExternalAuthConfig) {
		t.Fatalf("expected ErrInvalidExternalAuthConfig on nil install after configured, got %v", err)
	}
	if h.Policy() != p1 {
		t.Fatalf("expected policy to stay p1 (%p) after nil install attempt, got %p", p1, h.Policy())
	}
}

func TestHolder_CheckUID_Enforcement(t *testing.T) {
	h := NewHolder()
	p, err := sneatauth.NewReservedExternalUIDPolicy([]string{"system-bot", "admin@sneat.co"})
	if err != nil {
		t.Fatalf("failed to create policy: %v", err)
	}
	if err := h.Install(p); err != nil {
		t.Fatalf("failed to install policy: %v", err)
	}

	// Unreserved UID passes
	if err := h.CheckUID("ordinary-user-123"); err != nil {
		t.Fatalf("expected unreserved UID to pass, got %v", err)
	}
	if err := h.CheckRequiredUID("ordinary-user-123"); err != nil {
		t.Fatalf("expected unreserved required UID to pass, got %v", err)
	}

	// Reserved UID denied
	if err := h.CheckUID("system-bot"); !errors.Is(err, sneatauth.ErrReservedExternalUID) {
		t.Fatalf("expected ErrReservedExternalUID, got %v", err)
	}
	if err := h.CheckRequiredUID("system-bot"); !errors.Is(err, sneatauth.ErrReservedExternalUID) {
		t.Fatalf("expected ErrReservedExternalUID on required UID, got %v", err)
	}
	if err := h.CheckUID("admin@sneat.co"); !errors.Is(err, sneatauth.ErrReservedExternalUID) {
		t.Fatalf("expected ErrReservedExternalUID for admin@sneat.co, got %v", err)
	}

	// Empty and whitespace UID denied
	if err := h.CheckUID(""); !errors.Is(err, sneatauth.ErrInvalidExternalUID) {
		t.Fatalf("expected ErrInvalidExternalUID on empty UID, got %v", err)
	}
	if err := h.CheckUID("  \t\n  "); !errors.Is(err, sneatauth.ErrInvalidExternalUID) {
		t.Fatalf("expected ErrInvalidExternalUID on whitespace UID, got %v", err)
	}
	if err := h.CheckRequiredUID(""); !errors.Is(err, sneatauth.ErrInvalidExternalUID) {
		t.Fatalf("expected ErrInvalidExternalUID on empty required UID, got %v", err)
	}
}

func TestHolder_ConcurrentAccess(t *testing.T) {
	h := NewHolder()
	p, err := sneatauth.NewReservedExternalUIDPolicy([]string{"reserved-agent", "root"})
	if err != nil {
		t.Fatalf("failed to create policy: %v", err)
	}
	if err := h.Install(p); err != nil {
		t.Fatalf("failed to install policy: %v", err)
	}

	var wg sync.WaitGroup
	workers := 20
	iterations := 100

	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			for j := 0; j < iterations; j++ {
				// Concurrent idempotent installs
				_ = h.Install(p)

				// Concurrent reads of allowed UID
				if err := h.CheckUID("user-allowed"); err != nil {
					t.Errorf("worker %d: unexpected error on allowed UID: %v", workerID, err)
				}

				// Concurrent reads of reserved UID
				if err := h.CheckUID("reserved-agent"); !errors.Is(err, sneatauth.ErrReservedExternalUID) {
					t.Errorf("worker %d: expected ErrReservedExternalUID, got %v", workerID, err)
				}
			}
		}(i)
	}

	wg.Wait()
}

func TestGlobalPolicy_Functions(t *testing.T) {
	if os.Getenv("TEST_GLOBAL_POLICY_PROCESS") == "1" {
		// 1. Prior to installation, CurrentPolicy() is nil and CheckUID preserves legacy nil behavior.
		if p := CurrentPolicy(); p != nil {
			t.Fatalf("expected nil policy initially, got %v", p)
		}
		if err := CheckUID("user-allowed"); err != nil {
			t.Fatalf("expected nil from unconfigured CheckUID, got %v", err)
		}
		if err := CheckRequiredUID(""); !errors.Is(err, sneatauth.ErrInvalidExternalUID) {
			t.Fatalf("expected ErrInvalidExternalUID for empty required UID, got %v", err)
		}

		p, err := sneatauth.NewReservedExternalUIDPolicy([]string{"reserved-agent", "root"})
		if err != nil {
			t.Fatalf("failed to create policy: %v", err)
		}

		// 2. Install policy into package global holder.
		if err := InstallPolicy(p); err != nil {
			t.Fatalf("expected InstallPolicy to succeed, got %v", err)
		}
		if CurrentPolicy() != p {
			t.Fatalf("expected CurrentPolicy() to return installed policy, got %v", CurrentPolicy())
		}

		// 3. Check UID enforcement via global functions.
		if err := CheckUID("user-allowed"); err != nil {
			t.Fatalf("expected allowed UID to pass, got %v", err)
		}
		if err := CheckUID("reserved-agent"); !errors.Is(err, sneatauth.ErrReservedExternalUID) {
			t.Fatalf("expected ErrReservedExternalUID, got %v", err)
		}
		if err := CheckRequiredUID("user-allowed"); err != nil {
			t.Fatalf("expected allowed required UID to pass, got %v", err)
		}
		if err := CheckRequiredUID("reserved-agent"); !errors.Is(err, sneatauth.ErrReservedExternalUID) {
			t.Fatalf("expected ErrReservedExternalUID for required UID, got %v", err)
		}

		// 4. Idempotent re-install.
		if err := InstallPolicy(p); err != nil {
			t.Fatalf("expected idempotent InstallPolicy to succeed, got %v", err)
		}

		// 5. Conflicting install fails.
		p2, err := sneatauth.NewReservedExternalUIDPolicy([]string{"other"})
		if err != nil {
			t.Fatalf("failed to create second policy: %v", err)
		}
		if err := InstallPolicy(p2); !errors.Is(err, sneatauth.ErrInvalidExternalAuthConfig) {
			t.Fatalf("expected ErrInvalidExternalAuthConfig on second policy, got %v", err)
		}
		return
	}

	// The parent exercises the wrappers without installing process-global state.
	if p := CurrentPolicy(); p != nil {
		t.Fatalf("parent policy must remain unconfigured, got %v", p)
	}
	if err := CheckUID("user-allowed"); err != nil {
		t.Fatalf("unconfigured parent CheckUID: %v", err)
	}
	if err := CheckRequiredUID("user-allowed"); err != nil {
		t.Fatalf("unconfigured parent CheckRequiredUID: %v", err)
	}
	if err := InstallPolicy(nil); !errors.Is(err, sneatauth.ErrInvalidExternalAuthConfig) {
		t.Fatalf("nil policy installation must fail, got %v", err)
	}

	cmd := exec.Command(os.Args[0], "-test.run=^TestGlobalPolicy_Functions$")
	cmd.Env = append(os.Environ(), "TEST_GLOBAL_POLICY_PROCESS=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("subprocess failed: %v\nOutput: %s", err, string(out))
	}
	if p := CurrentPolicy(); p != nil {
		t.Fatalf("child installation changed parent policy: %v", p)
	}
}
