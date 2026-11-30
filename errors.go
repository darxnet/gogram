package gogram

import (
	"errors"
	"net/http"
	"time"
)

const defaultTimeoutOnError = 5 * time.Second

// Error represents a generic gogram error.
//
// A known Telegram description has its own Error that is a kind of the
// error of its status code, so errors.Is matches both:
// ErrBadRequestChatNotFound is also an ErrBadRequest.
type Error struct {
	Code int
	Text string

	kindOf *Error // the general error this one is a kind of, see Is
}

func (e *Error) Error() string {
	return e.Text
}

// Is reports whether e is a kind of target: ErrBadRequestChatNotFound is
// an ErrBadRequest. It does not wrap target, so errors.Unwrap returns nil.
func (e *Error) Is(target error) bool {
	return e.kindOf != nil && target == e.kindOf
}

// APIError represents a Telegram API error with a description.
type APIError struct {
	Err         error
	Description string
}

func (e *APIError) Error() string {
	if e.Description == "" {
		return e.Err.Error()
	}

	return e.Description
}

func (e *APIError) Unwrap() error {
	return e.Err
}

// RetryError represents a rate limit error.
// It contains the duration to wait before retrying the request.
type RetryError struct {
	Err        error
	RetryAfter time.Duration
}

func (e *RetryError) Error() string {
	return e.Err.Error()
}

func (e *RetryError) Unwrap() error {
	return e.Err
}

// MigrateError represents a chat migration error.
// It indicates that the group has been migrated to a supergroup with a new identifier.
type MigrateError struct {
	Err             error
	MigrateToChatID int64
}

func (e *MigrateError) Error() string {
	return e.Err.Error()
}

func (e *MigrateError) Unwrap() error {
	return e.Err
}

// NewError creates a new Error with the given code and text.
func NewError(code int, text string) error {
	return &Error{Code: code, Text: text}
}

// newKindError creates the Error of a known description: a kind of kindOf,
// with its status code.
func newKindError(kindOf *Error, text string) error {
	return &Error{Code: kindOf.Code, Text: text, kindOf: kindOf}
}

// Status errors that known descriptions are kinds of. Typed *Error, unlike
// the exported errors they back, so newKindError takes no other error.
var (
	errBadRequest = &Error{Code: http.StatusBadRequest, Text: http.StatusText(http.StatusBadRequest)}
	errForbidden  = &Error{Code: http.StatusForbidden, Text: http.StatusText(http.StatusForbidden)}
	errNotFound   = &Error{Code: http.StatusNotFound, Text: http.StatusText(http.StatusNotFound)}
	errConflict   = &Error{Code: http.StatusConflict, Text: http.StatusText(http.StatusConflict)}
)

func genError(code int, text, description string, params *ResponseParameters) error {
	switch code {
	case http.StatusBadRequest:
		// "EOF" means Telegram hit the end of our request body early
		// (connection dropped mid-upload): transient, retried when the
		// body can be rewound.
		if description == errTextEOF {
			return &RetryError{Err: ErrEOF, RetryAfter: defaultTimeoutOnError}
		}

		return &APIError{
			Err:         genErrorBadRequest(description),
			Description: description,
		}

	case http.StatusUnauthorized:
		return &APIError{
			Err:         ErrUnauthorized,
			Description: description,
		}

	case http.StatusForbidden:
		return &APIError{
			Err:         genErrorForbidden(description),
			Description: description,
		}

	case http.StatusNotFound:
		return &APIError{
			Err:         genErrorNotFound(description),
			Description: description,
		}

	case http.StatusConflict:
		return &APIError{
			Err:         genErrorConflict(description),
			Description: description,
		}

	case http.StatusTooManyRequests:
		var retryAfter time.Duration

		if params != nil && params.RetryAfter != 0 {
			retryAfter = time.Duration(params.RetryAfter) * time.Second
		} else {
			retryAfter = defaultTimeoutOnError
		}

		return &RetryError{
			Err:        ErrTooManyRequests,
			RetryAfter: retryAfter,
		}

	case http.StatusInternalServerError:
		return &RetryError{
			Err:        ErrInternalServerError,
			RetryAfter: defaultTimeoutOnError,
		}

	case http.StatusBadGateway:
		return &RetryError{
			Err:        ErrBadGateway,
			RetryAfter: defaultTimeoutOnError,
		}

	case http.StatusServiceUnavailable:
		return &RetryError{
			Err:        ErrServiceUnavailable,
			RetryAfter: defaultTimeoutOnError,
		}

	case http.StatusGatewayTimeout:
		return &RetryError{
			Err:        ErrGatewayTimeout,
			RetryAfter: defaultTimeoutOnError,
		}

	default:
		return &APIError{
			Err:         &Error{Code: code, Text: text},
			Description: description,
		}
	}
}

// Base API errors returned by Telegram.
var (
	// ErrBadRequest indicates an invalid request payload or parameters.
	ErrBadRequest error = errBadRequest
	// ErrUnauthorized indicates missing or invalid authentication.
	ErrUnauthorized = NewError(http.StatusUnauthorized, http.StatusText(http.StatusUnauthorized))
	// ErrForbidden indicates that the operation is not allowed.
	ErrForbidden error = errForbidden
	// ErrNotFound indicates that the requested resource does not exist.
	ErrNotFound error = errNotFound
	// ErrConflict indicates a conflicting request state.
	ErrConflict error = errConflict
	// ErrTooManyRequests indicates that rate limits were exceeded.
	ErrTooManyRequests = NewError(http.StatusTooManyRequests, http.StatusText(http.StatusTooManyRequests))
	// ErrInternalServerError indicates an internal Telegram server error.
	ErrInternalServerError = NewError(http.StatusInternalServerError, http.StatusText(http.StatusInternalServerError))
	// ErrBadGateway indicates a Telegram upstream gateway failure.
	ErrBadGateway = NewError(http.StatusBadGateway, http.StatusText(http.StatusBadGateway))
	// ErrServiceUnavailable indicates temporary Telegram service unavailability.
	ErrServiceUnavailable = NewError(http.StatusServiceUnavailable, http.StatusText(http.StatusServiceUnavailable))
	// ErrGatewayTimeout indicates a Telegram upstream timeout.
	ErrGatewayTimeout = NewError(http.StatusGatewayTimeout, http.StatusText(http.StatusGatewayTimeout))

	// ErrEOF indicates Telegram answered "EOF": a bare "EOF" or empty body,
	// or a 400 with description "EOF". The client wraps it in a [RetryError].
	ErrEOF = NewError(http.StatusBadRequest, errTextEOF)
)

// Error texts of known Telegram descriptions; constants so genError* can
// switch on them without method calls.
//
//nolint:lll
const (
	errTextWrongRemoteFileID    = "Bad Request: wrong remote file identifier specified: Wrong character in the string"
	errTextDocumentAsPhoto      = "Bad Request: can't use file of type Document as Photo"
	errTextParticipantIDInvalid = "Bad Request: PARTICIPANT_ID_INVALID"
	errTextChatNotFound         = "Bad Request: chat not found"
	errTextFileMustBeNonEmpty   = "Bad Request: file must be non-empty"
	errTextFrozenMethodInvalid  = "Bad Request: FROZEN_METHOD_INVALID"
	errTextUserNotFound         = "Bad Request: user not found"
	errTextPeerIDInvalid        = "Bad Request: PEER_ID_INVALID"
	errTextBotBlockedByUser     = "Forbidden: bot was blocked by the user"
	errTextUserDeactivated      = "Forbidden: user is deactivated"
	errTextCantInitiate         = "Forbidden: bot can't initiate conversation with a user"
	errTextCantSendToBots       = "Forbidden: bot can't send messages to bots"
	errTextBanned               = "Contact https://t.me/BotSupport for assistance"
	errTextConflictWithBot      = "Conflict: terminated by other getUpdates request; make sure that only one bot instance is running"
	errTextEOF                  = "EOF"
	errTextConflictWebhook      = "Conflict: can't use getUpdates method while webhook is active; use deleteWebhook to delete the webhook first"
)

// Known custom bad request errors returned by Telegram.
var (
	// ErrBadRequestWrongRemoteFileIdentifierSpecified indicates a malformed file_id.
	ErrBadRequestWrongRemoteFileIdentifierSpecified = newKindError(errBadRequest, errTextWrongRemoteFileID)
	// ErrBadRequestCantUseFileOfTypeDocumentAsPhoto indicates a document file_id sent as a photo.
	ErrBadRequestCantUseFileOfTypeDocumentAsPhoto = newKindError(errBadRequest, errTextDocumentAsPhoto)
	// ErrBadRequestParticipantIDInvalid indicates the bot cannot access this user yet.
	ErrBadRequestParticipantIDInvalid = newKindError(errBadRequest, errTextParticipantIDInvalid)
	// ErrBadRequestChatNotFound indicates that the target chat does not exist or is inaccessible.
	ErrBadRequestChatNotFound = newKindError(errBadRequest, errTextChatNotFound)
	// ErrBadRequestFileMustBeNonEmpty indicates that an uploaded file is empty.
	ErrBadRequestFileMustBeNonEmpty = newKindError(errBadRequest, errTextFileMustBeNonEmpty)
	// ErrBadRequestFrozenMethodInvalid indicates that Telegram froze the bot
	// (usually its owner's account) and allows only a few methods; others fail
	// until the freeze is lifted, so retrying does not help.
	ErrBadRequestFrozenMethodInvalid = newKindError(errBadRequest, errTextFrozenMethodInvalid)
	// ErrBadRequestUserNotFound indicates that the bot does not know this user.
	ErrBadRequestUserNotFound = newKindError(errBadRequest, errTextUserNotFound)
	// ErrBadRequestPeerIDInvalid indicates that the bot has never seen this chat
	// or user, or the identifier is malformed.
	ErrBadRequestPeerIDInvalid = newKindError(errBadRequest, errTextPeerIDInvalid)
)

// genErrorBadRequest returns the error of a known description, or ErrBadRequest.
func genErrorBadRequest(description string) error {
	switch description {
	case errTextWrongRemoteFileID:
		return ErrBadRequestWrongRemoteFileIdentifierSpecified

	case errTextDocumentAsPhoto:
		return ErrBadRequestCantUseFileOfTypeDocumentAsPhoto

	case errTextParticipantIDInvalid:
		return ErrBadRequestParticipantIDInvalid

	case errTextChatNotFound:
		return ErrBadRequestChatNotFound

	case errTextFileMustBeNonEmpty:
		return ErrBadRequestFileMustBeNonEmpty

	case errTextFrozenMethodInvalid:
		return ErrBadRequestFrozenMethodInvalid

	case errTextUserNotFound:
		return ErrBadRequestUserNotFound

	case errTextPeerIDInvalid:
		return ErrBadRequestPeerIDInvalid

	default:
		return ErrBadRequest
	}
}

// Forbidden errors returned by Telegram.
var (
	// ErrForbiddenBotWasBlockedByTheUser indicates that the user blocked the bot.
	ErrForbiddenBotWasBlockedByTheUser = newKindError(errForbidden, errTextBotBlockedByUser)
	// ErrForbiddenUserIsDeactivated indicates that the user deleted the account
	// or Telegram banned it.
	ErrForbiddenUserIsDeactivated = newKindError(errForbidden, errTextUserDeactivated)
	// ErrForbiddenBotCantInitiateConversation indicates that the user never
	// started the bot.
	ErrForbiddenBotCantInitiateConversation = newKindError(errForbidden, errTextCantInitiate)
	// ErrForbiddenBotCantSendMessagesToBots indicates that the chat is another bot.
	ErrForbiddenBotCantSendMessagesToBots = newKindError(errForbidden, errTextCantSendToBots)
)

// genErrorForbidden returns the error of a known description, or ErrForbidden.
func genErrorForbidden(description string) error {
	switch description {
	case errTextBotBlockedByUser:
		return ErrForbiddenBotWasBlockedByTheUser

	case errTextUserDeactivated:
		return ErrForbiddenUserIsDeactivated

	case errTextCantInitiate:
		return ErrForbiddenBotCantInitiateConversation

	case errTextCantSendToBots:
		return ErrForbiddenBotCantSendMessagesToBots

	default:
		return ErrForbidden
	}
}

// IsRecipientUnreachable reports whether err means the bot cannot send to
// the chat until the other side acts: any 403 (the user blocked or never
// started the bot, deleted the account, or the bot left the group) or a 400
// saying the bot does not know the chat (chat not found, user not found,
// PEER_ID_INVALID, PARTICIPANT_ID_INVALID). Retrying the same call does not
// help; another bot the user has started may still reach them.
//
// A misconfigured token or chat ID gives the same errors for every chat, so
// a burst of them points at the caller rather than at the recipients.
func IsRecipientUnreachable(err error) bool {
	return errors.Is(err, ErrForbidden) ||
		errors.Is(err, ErrBadRequestChatNotFound) ||
		errors.Is(err, ErrBadRequestUserNotFound) ||
		errors.Is(err, ErrBadRequestPeerIDInvalid) ||
		errors.Is(err, ErrBadRequestParticipantIDInvalid)
}

// Not-found flavored errors returned by Telegram.
var (
	// ErrNotFoundBanned indicates that the bot has been banned.
	ErrNotFoundBanned = newKindError(errNotFound, errTextBanned)
)

// genErrorNotFound returns the error of a known description, or ErrNotFound.
func genErrorNotFound(description string) error {
	switch description {
	case errTextBanned:
		return ErrNotFoundBanned

	default:
		return ErrNotFound
	}
}

// Conflict errors returned by Telegram.
var (
	// ErrConflictWithBot indicates another getUpdates consumer is already running.
	ErrConflictWithBot = newKindError(errConflict, errTextConflictWithBot)
	// ErrConflictWebhookActive indicates getUpdates was called while a webhook is set;
	// [Client.Start] deletes the webhook and retries on it.
	ErrConflictWebhookActive = newKindError(errConflict, errTextConflictWebhook)
)

// genErrorConflict returns the error of a known description, or ErrConflict.
func genErrorConflict(description string) error {
	switch description {
	case errTextConflictWithBot:
		return ErrConflictWithBot

	case errTextConflictWebhook:
		return ErrConflictWebhookActive

	default:
		return ErrConflict
	}
}
