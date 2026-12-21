package webapp_test

import (
	"crypto/ed25519"
	"strings"
	"testing"
	"time"

	"github.com/darxnet/gogram/webapp"
)

func TestValidatePanicsOnMisuse(t *testing.T) {
	t.Parallel()

	key := make(ed25519.PublicKey, ed25519.PublicKeySize)

	tests := []struct {
		name string
		call func()
		want string
	}{
		{
			name: "empty bot token",
			call: func() { _, _ = webapp.Validate(knownInitData, "", 0) },
			want: "webapp: empty bot token",
		},
		{
			name: "negative maxAge",
			call: func() { _, _ = webapp.Validate(knownInitData, testToken, -time.Second) },
			want: "webapp: negative maxAge",
		},
		{
			name: "bot id zero",
			call: func() { _, _ = webapp.ValidateThirdParty(knownInitData, 0, key, 0) },
			want: "webapp: bot id must be positive",
		},
		{
			name: "short key",
			call: func() { _, _ = webapp.ValidateThirdParty(knownInitData, 1, key[:31], 0) },
			want: "webapp: public key has 31 bytes",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			defer func() {
				got, _ := recover().(string)
				if !strings.HasPrefix(got, tt.want) {
					t.Fatalf("panic: got %q, want prefix %q", got, tt.want)
				}
			}()

			tt.call()
		})
	}
}
