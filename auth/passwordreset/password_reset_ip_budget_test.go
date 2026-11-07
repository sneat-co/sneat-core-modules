package passwordreset

import (
	"context"
	"encoding/json/v2"
	"errors"
	"net/http"
	"strings"
	"testing"
)

func TestTrustedIPAdmissionPrecedesEmailBudget(t *testing.T) {
	for _, tc := range []struct {
		name         string
		ipAllowed    bool
		ipError      error
		emailAllowed bool
		emailError   error
		wantEmail    bool
		wantSent     bool
		wantOutcome  Outcome
	}{
		{name: "limited IP cannot spend email budget", wantOutcome: OutcomeRateLimited},
		{name: "unavailable IP cannot spend email budget", ipAllowed: true, ipError: errors.New("IP limiter unavailable"), wantOutcome: OutcomeRateLimitError},
		{name: "email denial still refuses", ipAllowed: true, wantEmail: true, wantOutcome: OutcomeRateLimited},
		{name: "email failure still refuses", ipAllowed: true, emailAllowed: true, emailError: errors.New("email limiter unavailable"), wantEmail: true, wantOutcome: OutcomeRateLimitError},
		{name: "both admissions required for delivery", ipAllowed: true, emailAllowed: true, wantEmail: true, wantSent: true, wantOutcome: OutcomeAccepted},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls []string
			var outcomes []Outcome
			generator := new(testLinkGenerator)
			sender := new(recordingSender)
			service, err := NewService(Config{
				Products:        []Product{{Origin: "https://datatug.app", Brand: "DataTug"}},
				LinkGenerator:   generator,
				Sender:          sender,
				TrustedClientIP: func(*http.Request) string { return "203.0.113.9" },
				Observer:        ObserverFunc(func(_ context.Context, outcome Outcome) { outcomes = append(outcomes, outcome) }),
				Limiter: limiterFunc(func(_ context.Context, key string) (bool, error) {
					calls = append(calls, key)
					if key == ipKey("203.0.113.9") {
						return tc.ipAllowed, tc.ipError
					}
					if key != emailKey("person@example.com") {
						t.Fatalf("unexpected limiter key %q", key)
					}
					return tc.emailAllowed, tc.emailError
				}),
			})
			if err != nil {
				t.Fatal(err)
			}
			response := postReset(t, registerTestHandler(t, service), "https://datatug.app", `{"email":"person@example.com"}`)
			wantCalls := []string{ipKey("203.0.113.9")}
			if tc.wantEmail {
				wantCalls = append(wantCalls, emailKey("person@example.com"))
			}
			if strings.Join(calls, ",") != strings.Join(wantCalls, ",") {
				t.Fatalf("limiter admissions %v, want %v", calls, wantCalls)
			}
			if response.Code != http.StatusAccepted || response.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("status=%d cache=%q", response.Code, response.Header().Get("Cache-Control"))
			}
			var body map[string]bool
			if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil || len(body) != 1 || !body["ok"] {
				t.Fatalf("nonuniform accepted body: %s", response.Body.String())
			}
			if len(outcomes) != 1 || outcomes[0] != tc.wantOutcome {
				t.Fatalf("outcomes=%v, want one %s", outcomes, tc.wantOutcome)
			}
			if (generator.settings != nil) != tc.wantSent || (len(sender.emails) == 1) != tc.wantSent {
				t.Fatalf("generated=%t sent=%d, want delivery=%t", generator.settings != nil, len(sender.emails), tc.wantSent)
			}
		})
	}
}
