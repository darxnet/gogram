package gogram_test

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/darxnet/gogram"
)

// callWithError returns the error a call gets when Telegram answers with
// code and description.
func callWithError(t *testing.T, code int, description string) error {
	t.Helper()

	client, err := gogram.NewClient(testToken, gogram.WithHTTPClient(&http.Client{
		Transport: roundTripperFunc(func(req *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: code,
				Status:     http.StatusText(code),
				Body: io.NopCloser(strings.NewReader(fmt.Sprintf(
					`{"ok":false,"error_code":%d,"description":%q}`, code, description,
				))),
				Header:  http.Header{},
				Request: req,
			}, nil
		}),
	}))
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	_, err = client.SendMessage(t.Context(), &gogram.SendMessageParams{
		ChatID: gogram.ID(1),
		Text:   "x",
	})
	if err == nil {
		t.Fatal("err = nil")
	}

	return err
}

// TestRecipientErrors validates the sentinels of errors about the recipient
// and which of them IsRecipientUnreachable reports.
func TestRecipientErrors(t *testing.T) {
	t.Parallel()

	tests := []struct {
		code        int
		description string
		base        error
		sentinel    error
		unreachable bool
	}{
		{
			http.StatusForbidden, "Forbidden: bot was blocked by the user",
			gogram.ErrForbidden, gogram.ErrForbiddenBotWasBlockedByTheUser, true,
		},
		{
			http.StatusForbidden, "Forbidden: user is deactivated",
			gogram.ErrForbidden, gogram.ErrForbiddenUserIsDeactivated, true,
		},
		{
			http.StatusForbidden, "Forbidden: bot can't initiate conversation with a user",
			gogram.ErrForbidden, gogram.ErrForbiddenBotCantInitiateConversation, true,
		},
		{
			http.StatusForbidden, "Forbidden: bot can't send messages to bots",
			gogram.ErrForbidden, gogram.ErrForbiddenBotCantSendMessagesToBots, true,
		},
		{
			http.StatusForbidden, "Forbidden: bot was kicked from the group chat",
			gogram.ErrForbidden, nil, true,
		},
		{
			http.StatusBadRequest, "Bad Request: chat not found",
			gogram.ErrBadRequest, gogram.ErrBadRequestChatNotFound, true,
		},
		{
			http.StatusBadRequest, "Bad Request: user not found",
			gogram.ErrBadRequest, gogram.ErrBadRequestUserNotFound, true,
		},
		{
			http.StatusBadRequest, "Bad Request: PEER_ID_INVALID",
			gogram.ErrBadRequest, gogram.ErrBadRequestPeerIDInvalid, true,
		},
		{
			http.StatusBadRequest, "Bad Request: PARTICIPANT_ID_INVALID",
			gogram.ErrBadRequest, gogram.ErrBadRequestParticipantIDInvalid, true,
		},
		{
			http.StatusBadRequest, "Bad Request: message is too long",
			gogram.ErrBadRequest, nil, false,
		},
		{
			http.StatusBadRequest, "Bad Request: FROZEN_METHOD_INVALID",
			gogram.ErrBadRequest, gogram.ErrBadRequestFrozenMethodInvalid, false,
		},
		{
			http.StatusUnauthorized, "Unauthorized",
			gogram.ErrUnauthorized, nil, false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.description, func(t *testing.T) {
			t.Parallel()

			err := callWithError(t, tt.code, tt.description)

			if !errors.Is(err, tt.base) {
				t.Errorf("err = %v, want it to match %v", err, tt.base)
			}

			if tt.sentinel != nil && !errors.Is(err, tt.sentinel) {
				t.Errorf("err = %v, want it to match %v", err, tt.sentinel)
			}

			if got := err.Error(); got != tt.description {
				t.Errorf("err.Error() = %q, want %q", got, tt.description)
			}

			if got := gogram.IsRecipientUnreachable(err); got != tt.unreachable {
				t.Errorf("IsRecipientUnreachable() = %v, want %v", got, tt.unreachable)
			}
		})
	}
}

func TestIsRecipientUnreachable_Nil(t *testing.T) {
	t.Parallel()

	if gogram.IsRecipientUnreachable(nil) {
		t.Fatal("IsRecipientUnreachable(nil) = true")
	}
}
