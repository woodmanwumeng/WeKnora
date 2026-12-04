package federation

import "errors"

var (
	ErrUnknownKID          = errors.New("federation: unknown kid")
	ErrReplay              = errors.New("federation: assertion replayed")
	ErrInvalidAssertion    = errors.New("federation: invalid assertion")
	ErrUserDisabled        = errors.New("federation: user disabled")
	ErrRedisRequired       = errors.New("federation: redis is required")
	ErrIdentityExists      = errors.New("federation: external identity already exists")
	ErrNotFederatedUser    = errors.New("federation: user is not a federated user")
	ErrPlaceholderConflict = errors.New("federation: placeholder email is held by a non-federated user")
)
