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
	ErrSpaceNotFound       = errors.New("federation: bot space not found")
	ErrHandleTaken         = errors.New("federation: bot handle is already taken")
	ErrInvalidSpace        = errors.New("federation: invalid bot space request")
	ErrFieldForbidden      = errors.New("federation: only a system administrator may change this field")
)

type spaceValidationError struct{ reason string }

func (e *spaceValidationError) Error() string { return e.reason }
func (e *spaceValidationError) Unwrap() error { return ErrInvalidSpace }

func invalidSpace(reason string) error { return &spaceValidationError{reason: reason} }
