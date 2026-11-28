package domain

import "errors"

var (
	ErrScheduleReofferRequired    = errors.New("schedule requires a replacement offer")
	ErrCompanyNotFound            = errors.New("company not found")
	ErrCompanyAlreadyExists       = errors.New("company already exists")
	ErrCompanyVersionConflict     = errors.New("company version conflict")
	ErrInvalidCompanyProfile      = errors.New("invalid company profile")
	ErrInvalidIfMatch             = errors.New("invalid if-match")
	ErrProductNotFound            = errors.New("product not found")
	ErrApplicationNotFound        = errors.New("application not found")
	ErrApplicationVersionConflict = errors.New("application version conflict")
	ErrPartnerDraftHandedOff      = errors.New("partner draft handed off to bank")
	ErrApplicationNotDraft        = errors.New("application is not a draft")
	ErrInvalidApplicationPatch    = errors.New("invalid application patch")
	ErrApplicationDocumentState   = errors.New("application does not accept documents")
	ErrApplicationDocumentType    = errors.New("document type is not allowed")
	ErrInvalidDocumentUpload      = errors.New("invalid document upload")
	ErrDocumentNotFound           = errors.New("document not found")
	ErrStorageUnavailable         = errors.New("document storage unavailable")
	ErrIdempotencyConflict        = errors.New("idempotency conflict")
	ErrInvalidApplication         = errors.New("invalid application")
	ErrApplicationInfoConflict    = errors.New("application info response conflicts with current state")
	ErrInvalidInfoResponse        = errors.New("invalid application info response")
	ErrApplicationOfferConflict   = errors.New("application offer action conflicts with current state")
	ErrInvalidOfferAction         = errors.New("invalid offer action")
	ErrApplicationSignConflict    = errors.New("application sign action conflicts with current state")
	ErrInvalidSignAction          = errors.New("invalid sign action")
	ErrApplicationCancelConflict  = errors.New("application cancellation conflicts with current state")
	ErrInvalidCancelAction        = errors.New("invalid application cancellation")
)

var (
	ErrProfileIdentityImmutable = errors.New("profile identity is immutable")
	ErrStaleInfoRequest         = errors.New("stale info request")
)
