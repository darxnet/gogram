package webapp_test

import (
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"maps"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/darxnet/gogram/webapp"
)

const testToken = "123456:TEST-token_for-webapp"

// knownInitData was signed with testToken by an independent implementation
// of the documented algorithm (Python's hmac and hashlib), so it checks
// Validate against the documentation rather than against itself.
const knownInitData = "auth_date=1766300000&query_id=AAHdF6IQAAAAAN0XohDhrOrc" +
	"&user=%7B%22id%22%3A279058397%2C%22first_name%22%3A%22Vladislav%22%2C%22last_name%22%3A%22Kibenko%22" +
	"%2C%22username%22%3A%22vdkfrost%22%2C%22language_code%22%3A%22ru%22%2C%22is_premium%22%3Atrue" +
	"%2C%22allows_write_to_pm%22%3Atrue%2C%22photo_url%22%3A%22https%3A%2F%2Ft.me%2Fi%2Fuserpic%2F320%2Fa.svg%22%7D" +
	"&signature=c2lnbmF0dXJl&hash=541dfdff76aa2f7d7bc81cc9b214c89efbd4868620e93680348a256c08814277"

// lines joins the fields except the excluded keys as the data-check-string.
func lines(fields map[string]string, exclude ...string) string {
	var b strings.Builder

	for _, key := range slices.Sorted(maps.Keys(fields)) {
		if slices.Contains(exclude, key) {
			continue
		}

		if b.Len() > 0 {
			b.WriteByte('\n')
		}

		b.WriteString(key + "=" + fields[key])
	}

	return b.String()
}

// withHash returns fields as init data with the hash Telegram would add.
func withHash(fields map[string]string, token string) string {
	secret := hmac.New(sha256.New, []byte("WebAppData"))
	secret.Write([]byte(token))

	mac := hmac.New(sha256.New, secret.Sum(nil))
	mac.Write([]byte(lines(fields, "hash")))

	values := url.Values{"hash": {hex.EncodeToString(mac.Sum(nil))}}
	for key, value := range fields {
		values.Set(key, value)
	}

	return values.Encode()
}

// withSignature returns fields as init data with the Ed25519 signature
// Telegram would add for botID.
func withSignature(fields map[string]string, botID int64, priv ed25519.PrivateKey) string {
	data := strconv.FormatInt(botID, 10) + ":WebAppData\n" + lines(fields, "hash", "signature")

	values := url.Values{"signature": {base64.RawURLEncoding.EncodeToString(ed25519.Sign(priv, []byte(data)))}}
	for key, value := range fields {
		values.Set(key, value)
	}

	return values.Encode()
}

func now() string { return strconv.FormatInt(time.Now().Unix(), 10) }

func TestValidateKnownVector(t *testing.T) {
	t.Parallel()

	data, err := webapp.Validate(knownInitData, testToken, 0)
	if err != nil {
		t.Fatalf("Validate: %v", err)
	}

	if data.QueryID != "AAHdF6IQAAAAAN0XohDhrOrc" {
		t.Errorf("QueryID: got %q, want AAHdF6IQAAAAAN0XohDhrOrc", data.QueryID)
	}

	if want := time.Unix(1766300000, 0); !data.AuthDate.Equal(want) {
		t.Errorf("AuthDate: got %v, want %v", data.AuthDate, want)
	}

	want := webapp.User{
		ID: 279058397, FirstName: "Vladislav", LastName: "Kibenko", Username: "vdkfrost", LanguageCode: "ru",
		IsPremium: true, AllowsWriteToPM: true, PhotoURL: "https://t.me/i/userpic/320/a.svg",
	}
	if data.User == nil || *data.User != want {
		t.Errorf("User: got %+v, want %+v", data.User, want)
	}
}

func TestValidate(t *testing.T) {
	t.Parallel()

	fresh := map[string]string{"auth_date": now(), "query_id": "q", "user": `{"id":7,"first_name":"Ann"}`}

	tests := []struct {
		name     string
		initData string
		maxAge   time.Duration
		wantErr  error
	}{
		{name: "fresh within maxAge", initData: withHash(fresh, testToken), maxAge: time.Hour},
		{
			name:     "expired",
			initData: withHash(map[string]string{"auth_date": "1000000000"}, testToken),
			maxAge:   time.Hour,
			wantErr:  webapp.ErrExpired,
		},
		{name: "maxAge 0 accepts old data", initData: withHash(map[string]string{"auth_date": "1000000000"}, testToken)},
		{name: "signature is covered by the hash", initData: strings.Replace(knownInitData, "c2lnbmF0dXJl", "Zm9yZ2Vk", 1),
			wantErr: webapp.ErrInvalid},
		{
			name:     "changed user",
			initData: strings.Replace(knownInitData, "Vladislav", "Mallory", 1),
			wantErr:  webapp.ErrInvalid,
		},
		{name: "other bot's token", initData: withHash(fresh, "654321:OTHER"), wantErr: webapp.ErrInvalid},
		{name: "no hash", initData: "auth_date=1&query_id=q", wantErr: webapp.ErrMalformed},
		{name: "hash not hex", initData: "auth_date=1&hash=zz", wantErr: webapp.ErrMalformed},
		{name: "not a query string", initData: "auth_date=%zz&hash=00", wantErr: webapp.ErrMalformed},
		{name: "field twice", initData: withHash(fresh, testToken) + "&query_id=q2", wantErr: webapp.ErrMalformed},
		{
			name:     "no auth_date",
			initData: withHash(map[string]string{"query_id": "q"}, testToken),
			wantErr:  webapp.ErrMalformed,
		},
		{
			name:     "user is not JSON",
			initData: withHash(map[string]string{"auth_date": now(), "user": "{"}, testToken),
			wantErr:  webapp.ErrMalformed,
		},
		{
			name:     "can_send_after is not a number",
			initData: withHash(map[string]string{"auth_date": now(), "can_send_after": "soon"}, testToken),
			wantErr:  webapp.ErrMalformed,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			_, err := webapp.Validate(tt.initData, testToken, tt.maxAge)
			if !errors.Is(err, tt.wantErr) || (tt.wantErr == nil && err != nil) {
				t.Fatalf("Validate: got %v, want %v", err, tt.wantErr)
			}
		})
	}
}

func TestValidateDecodesAllFields(t *testing.T) {
	t.Parallel()

	initData := withHash(map[string]string{
		"auth_date":                  "1766300000",
		"query_id":                   "q",
		"chat_join_request_query_id": "j",
		"user":                       `{"id":1,"first_name":"Ann","language_code":"uk"}`,
		"receiver":                   `{"id":2,"is_bot":true,"first_name":"Bot"}`,
		"chat":                       `{"id":-100,"type":"supergroup","title":"T","username":"t","photo_url":"p"}`,
		"chat_type":                  "supergroup",
		"chat_instance":              "-42",
		"start_param":                "ref_7",
		"can_send_after":             "30",
		"future_field":               "kept in the hash, ignored in the result",
	}, testToken)

	data, err := webapp.Validate(initData, testToken, 0)
	if err != nil {
		t.Fatalf("Validate: %v", err)
	}

	got := []string{
		data.QueryID, data.ChatJoinRequestQueryID, data.ChatType, data.ChatInstance, data.StartParam,
		data.CanSendAfter.String(), data.User.LanguageCode, data.Receiver.FirstName, data.Chat.Title,
	}
	want := []string{"q", "j", "supergroup", "-42", "ref_7", "30s", "uk", "Bot", "T"}

	if !slices.Equal(got, want) {
		t.Fatalf("fields: got %q, want %q", got, want)
	}

	if !data.Receiver.IsBot || data.Chat.ID != -100 {
		t.Fatalf("Receiver.IsBot, Chat.ID: got %v, %d; want true, -100", data.Receiver.IsBot, data.Chat.ID)
	}
}

func TestValidateThirdParty(t *testing.T) {
	t.Parallel()

	const botID = 123456

	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}

	fields := map[string]string{"auth_date": now(), "query_id": "q", "user": `{"id":7,"first_name":"Ann"}`}
	signed := withSignature(fields, botID, priv)

	tests := []struct {
		name     string
		initData string
		botID    int64
		wantErr  error
	}{
		{name: "valid", initData: signed, botID: botID},
		{name: "hash is not covered", initData: signed + "&hash=00ff", botID: botID},
		{name: "other bot", initData: signed, botID: botID + 1, wantErr: webapp.ErrInvalid},
		{name: "changed field", initData: strings.Replace(signed, "query_id=q", "query_id=x", 1), botID: botID,
			wantErr: webapp.ErrInvalid},
		{name: "no signature", initData: "auth_date=1&query_id=q", botID: botID, wantErr: webapp.ErrMalformed},
		{name: "signature not base64url", initData: "auth_date=1&signature=%2B%2F", botID: botID,
			wantErr: webapp.ErrMalformed},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			_, err := webapp.ValidateThirdParty(tt.initData, tt.botID, pub, time.Hour)
			if !errors.Is(err, tt.wantErr) || (tt.wantErr == nil && err != nil) {
				t.Fatalf("ValidateThirdParty: got %v, want %v", err, tt.wantErr)
			}
		})
	}
}

func TestValidateThirdPartyAcceptsPaddedSignature(t *testing.T) {
	t.Parallel()

	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}

	values, err := url.ParseQuery(withSignature(map[string]string{"auth_date": now()}, 1, priv))
	if err != nil {
		t.Fatalf("ParseQuery: %v", err)
	}

	// A 64-byte signature is 86 base64 characters, so padding adds "==".
	values.Set("signature", values.Get("signature")+"==")

	if _, err := webapp.ValidateThirdParty(values.Encode(), 1, pub, 0); err != nil {
		t.Fatalf("ValidateThirdParty: got %v, want nil", err)
	}
}

func TestBuiltInKeysAreEd25519(t *testing.T) {
	t.Parallel()

	for name, key := range map[string]ed25519.PublicKey{"ProductionKey": webapp.ProductionKey, "TestKey": webapp.TestKey} {
		if len(key) != ed25519.PublicKeySize {
			t.Errorf("%s: got %d bytes, want %d", name, len(key), ed25519.PublicKeySize)
		}
	}
}

func FuzzValidate(f *testing.F) {
	f.Add(knownInitData)
	f.Add("auth_date=1&hash=00")
	f.Add("")

	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		f.Fatalf("GenerateKey: %v", err)
	}

	f.Add(withSignature(map[string]string{"auth_date": "1", "user": `{"id":1}`}, 1, priv))

	f.Fuzz(func(t *testing.T, initData string) {
		// Arbitrary input must only ever produce one of the sentinel errors,
		// never a panic or an unclassified error.
		for _, err := range []error{
			second(webapp.Validate(initData, testToken, time.Hour)),
			second(webapp.ValidateThirdParty(initData, 1, pub, time.Hour)),
		} {
			if err != nil && !errors.Is(err, webapp.ErrMalformed) && !errors.Is(err, webapp.ErrInvalid) &&
				!errors.Is(err, webapp.ErrExpired) {
				t.Fatalf("unclassified error: %v", err)
			}
		}
	})
}

func second[T any](_ T, err error) error { return err }
