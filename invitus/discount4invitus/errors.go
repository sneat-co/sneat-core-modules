package discount4invitus

import (
	"errors"
	"fmt"

	"github.com/sneat-co/sneat-go-core/facade"
)

// Refusals of a discount. Each wraps facade.ErrBadRequest or
// facade.ErrForbidden, so an HTTP layer maps them without knowing them.
var (
	ErrUnknownProduct        = fmt.Errorf("%w: unknown discount product", facade.ErrBadRequest)
	ErrDiscountNotFound      = fmt.Errorf("%w: no such discount voucher or code", facade.ErrBadRequest)
	ErrWrongTargetType       = fmt.Errorf("%w: the invite is not a discount of this product", facade.ErrBadRequest)
	ErrAlreadyPurchased      = fmt.Errorf("%w: a first-purchase discount applies to the first purchase only", facade.ErrForbidden)
	ErrUserDiscountUsed      = fmt.Errorf("%w: this account already used its discount", facade.ErrForbidden)
	ErrVoucherUsed           = fmt.Errorf("%w: this voucher is already used", facade.ErrForbidden)
	ErrDiscountExpired       = fmt.Errorf("%w: this discount has expired", facade.ErrForbidden)
	ErrDiscountRevoked       = fmt.Errorf("%w: this discount was revoked", facade.ErrForbidden)
	ErrSelfDiscount          = fmt.Errorf("%w: you can not use your own discount", facade.ErrForbidden)
	ErrDiscountInUse         = fmt.Errorf("%w: this voucher is used or held by a checkout", facade.ErrForbidden)
	ErrNotDiscountOwner      = fmt.Errorf("%w: only its creator can revoke a discount", facade.ErrForbidden)
	ErrClaimMismatch         = fmt.Errorf("%w: the claim does not match the discount read", facade.ErrBadRequest)
	ErrClaimNotFound         = errors.New("no reserved discount claim for this charge")
	ErrClaimReleased         = errors.New("the discount claim of this charge was released")
	ErrClaimConsumed         = errors.New("the discount claim of this charge is consumed")
	ErrDiscountClaimTaken    = errors.New("the voucher or code claim holds another charge")
	ErrCodeIDExhausted       = errors.New("could not find a free discount code ID")
	ErrClaimNotConsumed      = errors.New("this charge's discount claim is not consumed")
	ErrInvalidDiscountInvite = fmt.Errorf("%w: the discount invite is invalid", facade.ErrBadRequest)
	ErrFixPointAfterWrite    = errors.New("run the referral fix point before any discount write in the transaction")
	ErrBadAdminLimit         = fmt.Errorf("%w: the admin list limit must be between 1 and %d", facade.ErrBadRequest, MaxAdminListLimit)
	ErrPeekedState           = errors.New("a state from PeekFirstDiscount can not be written; read it in the transaction")
)
