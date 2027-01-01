package tries4invitus

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"time"

	"github.com/sneat-co/sneat-go-core/facade"
)

// LimitedError means that nothing was looked up. Its text is for the person.
type LimitedError struct {
	Wait  time.Duration
	scope scope
}

// InviteWait tells how long the person has to wait. A bot finds it in an error
// through an interface with this method, and says it in the person's language.
func (e *LimitedError) InviteWait() time.Duration { return e.Wait }

func (e *LimitedError) seconds() int { return int(math.Ceil(e.Wait.Seconds())) }

func (e *LimitedError) Error() string {
	wait := "a minute"
	if minutes := (e.seconds() + 59) / 60; minutes > 1 {
		wait = fmt.Sprintf("%d minutes", minutes)
	} else if e.Wait <= busyWait {
		wait = "a moment"
	}
	why := "There were too many wrong invite links or PINs."
	if e.scope == overall || e.Wait <= busyWait {
		why = "We can not open invites right now."
	}
	return why + " Please try again in " + wait + ". A valid invite will work then."
}

// Unwrap makes a host that does not know this error refuse the request instead
// of reporting a failure.
func (e *LimitedError) Unwrap() error { return facade.ErrForbidden }

// Refuse answers 429 when err is a *LimitedError and reports whether it did.
func Refuse(w http.ResponseWriter, err error) bool {
	var limited *LimitedError
	if !errors.As(err, &limited) {
		return false
	}
	body, _ := json.Marshal(map[string]any{"error": map[string]any{
		"type": "too_many_tries", "message": limited.Error(), "retryAfterSeconds": limited.seconds(),
	}})
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Retry-After", strconv.Itoa(limited.seconds()))
	w.WriteHeader(http.StatusTooManyRequests)
	_, _ = w.Write(body)
	return true
}
