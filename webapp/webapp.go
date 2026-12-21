// Package webapp checks the init data a Telegram Mini App sends to its
// backend and decodes it, so the backend knows which user is calling it.
//
// A Mini App reads Telegram.WebApp.initData in the browser and sends that
// string to the bot's own server, for example in a request header:
//
//	data, err := webapp.Validate(r.Header.Get("X-Init-Data"), botToken, time.Hour)
//	if err != nil {
//		http.Error(w, "unauthorized", http.StatusUnauthorized)
//		return
//	}
//	// data.User.ID is the Telegram user who opened the Mini App.
//
// [Validate] checks the hash with the bot token, as the bot's server does.
// [ValidateThirdParty] checks the Ed25519 signature with Telegram's public
// key, for a service that knows only the bot id. Both follow
// https://core.telegram.org/bots/webapps#validating-data-received-via-the-mini-app.
//
// The init data is empty when the Mini App was opened from a reply keyboard
// button or from inline mode; data from those launches reaches the bot as a
// web_app_data service message or through answerWebAppQuery instead.
package webapp

import (
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

var (
	// ErrMalformed reports init data that is not a valid query string, lacks
	// the hash or signature to check, or has a field of the wrong type.
	ErrMalformed = errors.New("webapp: malformed init data")
	// ErrInvalid reports init data whose hash or signature does not match:
	// it was not issued by Telegram for this bot or was changed on the way.
	ErrInvalid = errors.New("webapp: init data does not match its hash or signature")
	// ErrExpired reports valid init data older than the maxAge passed to
	// [Validate] or [ValidateThirdParty].
	ErrExpired = errors.New("webapp: init data expired")
)

// Telegram's Ed25519 public keys for [ValidateThirdParty]: ProductionKey
// for bots on the production servers, TestKey for the test environment.
var (
	ProductionKey = mustKey("e7bf03a2fa4602af4580703d88dda5bb59f32ed8b02a56c187fe7d34caed242d")
	TestKey       = mustKey("40055058a4ee38156a06562e52eece92a771bcd8346a8c4615cb7376eddf72ec")
)

// InitData is the validated content of Telegram.WebApp.initData. Fields the
// launch did not provide are zero; see the field comments for when Telegram
// sends each one.
type InitData struct {
	// QueryID identifies the Mini App session for answerWebAppQuery
	// (launches from an inline keyboard button).
	QueryID string
	// ChatJoinRequestQueryID identifies the join request for
	// answerChatJoinRequestQuery.
	ChatJoinRequestQueryID string
	// User is the user who opened the Mini App.
	User *User
	// Receiver is the chat partner, for a launch from the attachment menu
	// in a private chat.
	Receiver *User
	// Chat is the group, supergroup or channel of an attachment menu launch,
	// or the chat a join request query belongs to.
	Chat *Chat
	// ChatType is the type of the chat a direct link was opened from:
	// "sender", "private", "group", "supergroup" or "channel".
	ChatType string
	// ChatInstance identifies the chat a direct link was opened from.
	ChatInstance string
	// StartParam is the startattach or startapp parameter of the link.
	StartParam string
	// CanSendAfter is how long to wait before answerWebAppQuery may send.
	CanSendAfter time.Duration
	// AuthDate is when the Mini App was opened.
	AuthDate time.Time
}

// User is a Mini App user (WebAppUser).
type User struct {
	ID                    int64  `json:"id"`
	IsBot                 bool   `json:"is_bot"` // set in Receiver only
	FirstName             string `json:"first_name"`
	LastName              string `json:"last_name"`
	Username              string `json:"username"`
	LanguageCode          string `json:"language_code"` // set in User only
	IsPremium             bool   `json:"is_premium"`
	AddedToAttachmentMenu bool   `json:"added_to_attachment_menu"`
	AllowsWriteToPM       bool   `json:"allows_write_to_pm"`
	PhotoURL              string `json:"photo_url"`
}

// Chat is the chat of a Mini App launch (WebAppChat).
type Chat struct {
	ID       int64  `json:"id"`
	Type     string `json:"type"` // "group", "supergroup" or "channel"
	Title    string `json:"title"`
	Username string `json:"username"`
	PhotoURL string `json:"photo_url"`
}

// Validate checks initData with the bot token, the way the bot's own server
// does, and returns its decoded fields.
//
// The hash must be the HMAC-SHA-256 of all other fields, sorted by key, one
// key=value per line, under the key HMAC-SHA-256("WebAppData", botToken).
// With maxAge > 0 the data must also be at most maxAge old by its auth_date,
// which limits how long a leaked init data string can be replayed; maxAge 0
// skips that check. The error wraps [ErrMalformed], [ErrInvalid] or
// [ErrExpired].
//
// Validate panics on an empty botToken or a negative maxAge: an empty token
// would accept data signed with an empty key, which anyone can produce.
func Validate(initData, botToken string, maxAge time.Duration) (*InitData, error) {
	if botToken == "" {
		panic("webapp: empty bot token")
	}

	values, err := parse(initData, maxAge)
	if err != nil {
		return nil, err
	}

	hash, err := hex.DecodeString(values.Get("hash"))
	if err != nil || len(hash) == 0 {
		return nil, fmt.Errorf("%w: hash is missing or not hex", ErrMalformed)
	}

	secret := hmac.New(sha256.New, []byte("WebAppData"))
	secret.Write([]byte(botToken))

	mac := hmac.New(sha256.New, secret.Sum(nil))
	mac.Write(dataCheckString(nil, values, "hash"))

	if !hmac.Equal(mac.Sum(nil), hash) {
		return nil, ErrInvalid
	}

	return decode(values, maxAge)
}

// ValidateThirdParty checks initData without the bot token, by its Ed25519
// signature, and returns its decoded fields. botID is the id of the bot the
// Mini App belongs to (the part of its token before the colon); key is
// [ProductionKey] or, for the test environment, [TestKey].
//
// The signature covers "<botID>:WebAppData" and then every field except
// hash and signature, sorted by key, one key=value per line. maxAge and the
// errors are as in [Validate].
//
// ValidateThirdParty panics on a botID <= 0, a key that is not an Ed25519
// public key, or a negative maxAge.
func ValidateThirdParty(initData string, botID int64, key ed25519.PublicKey, maxAge time.Duration) (*InitData, error) {
	if botID <= 0 {
		panic("webapp: bot id must be positive")
	}

	if len(key) != ed25519.PublicKeySize {
		panic(fmt.Sprintf("webapp: public key has %d bytes, want %d", len(key), ed25519.PublicKeySize))
	}

	values, err := parse(initData, maxAge)
	if err != nil {
		return nil, err
	}

	// Telegram sends the signature as unpadded base64url; padding is
	// accepted too.
	signature, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(values.Get("signature"), "="))
	if err != nil || len(signature) == 0 {
		return nil, fmt.Errorf("%w: signature is missing or not base64url", ErrMalformed)
	}

	data := strconv.AppendInt(nil, botID, 10)
	data = append(data, ":WebAppData\n"...)
	data = dataCheckString(data, values, "hash", "signature")

	if !ed25519.Verify(key, data, signature) {
		return nil, ErrInvalid
	}

	return decode(values, maxAge)
}

// parse splits initData into its fields. A key may appear only once: with
// two values it would be unclear which one the hash covers.
func parse(initData string, maxAge time.Duration) (url.Values, error) {
	if maxAge < 0 {
		panic("webapp: negative maxAge")
	}

	values, err := url.ParseQuery(initData)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrMalformed, err)
	}

	for key, vs := range values {
		if len(vs) > 1 {
			return nil, fmt.Errorf("%w: field %q appears %d times", ErrMalformed, key, len(vs))
		}
	}

	return values, nil
}

// dataCheckString appends the fields of values except the excluded keys to
// dst, sorted by key, as key=value lines joined by "\n".
func dataCheckString(dst []byte, values url.Values, exclude ...string) []byte {
	keys := make([]string, 0, len(values))
	for key := range values {
		if !slices.Contains(exclude, key) {
			keys = append(keys, key)
		}
	}

	slices.Sort(keys)

	for i, key := range keys {
		if i > 0 {
			dst = append(dst, '\n')
		}

		dst = append(dst, key...)
		dst = append(dst, '=')
		dst = append(dst, values.Get(key)...)
	}

	return dst
}

// decode turns checked fields into InitData and applies maxAge. It runs only
// after the hash or signature matched, so the JSON it parses is Telegram's.
func decode(values url.Values, maxAge time.Duration) (*InitData, error) {
	authDate, err := strconv.ParseInt(values.Get("auth_date"), 10, 64)
	if err != nil {
		return nil, fmt.Errorf("%w: auth_date: %w", ErrMalformed, err)
	}

	data := &InitData{
		QueryID:                values.Get("query_id"),
		ChatJoinRequestQueryID: values.Get("chat_join_request_query_id"),
		ChatType:               values.Get("chat_type"),
		ChatInstance:           values.Get("chat_instance"),
		StartParam:             values.Get("start_param"),
		AuthDate:               time.Unix(authDate, 0),
	}

	if maxAge > 0 && time.Since(data.AuthDate) > maxAge {
		opened := data.AuthDate.UTC().Format(time.RFC3339)
		return nil, fmt.Errorf("%w: opened at %s, older than %s", ErrExpired, opened, maxAge)
	}

	if s := values.Get("can_send_after"); s != "" {
		seconds, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("%w: can_send_after: %w", ErrMalformed, err)
		}

		data.CanSendAfter = time.Duration(seconds) * time.Second
	}

	for _, field := range []struct {
		key string
		dst any
	}{
		{"user", &data.User},
		{"receiver", &data.Receiver},
		{"chat", &data.Chat},
	} {
		if s := values.Get(field.key); s != "" {
			if err := json.Unmarshal([]byte(s), field.dst); err != nil {
				return nil, fmt.Errorf("%w: %s: %w", ErrMalformed, field.key, err)
			}
		}
	}

	return data, nil
}

func mustKey(s string) ed25519.PublicKey {
	key, err := hex.DecodeString(s)
	if err != nil || len(key) != ed25519.PublicKeySize {
		panic("webapp: bad built-in public key " + s)
	}

	return key
}
