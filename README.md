# gogram

[![Go Reference](https://pkg.go.dev/badge/github.com/darxnet/gogram.svg)](https://pkg.go.dev/github.com/darxnet/gogram)
[![Go](https://github.com/darxnet/gogram/actions/workflows/release.yml/badge.svg)](https://github.com/darxnet/gogram/actions/workflows/release.yml)
[![Coverage](https://codecov.io/gh/darxnet/gogram/graph/badge.svg)](https://codecov.io/gh/darxnet/gogram)

Telegram Bot API client for Go, generated from the official documentation,
built for high-load bots: one JSON pass per call, pooled buffers, an
allocation-free router, per-chat flood control and `context.Context`
everywhere.

```
go get github.com/darxnet/gogram
```

Requires Go 1.24.

## Quick start

```go
package main

import (
	"context"
	"log"
	"os"
	"os/signal"

	"github.com/darxnet/gogram"
)

func main() {
	router := gogram.NewRouter()

	router.HandleCommand("/start", func(ctx *gogram.Context, m *gogram.Message) error {
		return ctx.Reply("Hello, " + m.From.FirstName)
	})

	router.HandleOnMessage(func(ctx *gogram.Context, m *gogram.Message) error {
		return ctx.SendMessage(m.Text) // chat_id, thread and business connection come from the update
	})

	client, err := gogram.NewClient(os.Getenv("BOT_TOKEN"), gogram.WithRouter(router))
	if err != nil {
		log.Fatal(err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	if err := client.Start(ctx, nil); err != nil {
		log.Fatal(err)
	}
}
```

`Start` long-polls with 100 workers; updates of one chat always land on the
same worker, so handlers for a chat run in order. `StartWebhook` serves the
same router over HTTPS.

## Context

Every handler receives a `*gogram.Context`: it is a `context.Context` for the
update and carries typed accessors (`User()`, `Chat()`, `Message()`, `Text()`)
for any update type. Each Bot API method has a Context form that fills
`chat_id`, `message_id`, `callback_query_id`, thread and business ids from the
update and applies the client's default parse mode:

```go
ctx.SendChatAction(gogram.ChatActionTyping)
ctx.EditMessageText("done", gogram.WithEditMessageTextReplyMarkup(kb.Markup()))
ctx.AnswerCallbackQuery(gogram.WithAnswerCallbackQueryText("saved"))
ctx.DeleteMessage()
```

`User()`, `Chat()` and `Sender()` answer different questions: who the
update's `from` is, where it happened, and who did it. They differ when a
message is sent on behalf of a chat, where Telegram puts a fake user in
`from` for backward compatibility:

| Update | `User()` | `Chat()` | `Sender()` |
|---|---|---|---|
| a user writes in group G | the user | G | the user |
| an anonymous admin of G writes | GroupAnonymousBot | G | chat G |
| a user writes in G as channel C | Channel_Bot | G | chat C |
| C's post is forwarded to its discussion group G | a service account | G | chat C |
| a post in channel C | nil | C | chat C |
| an anonymous admin reacts in G | nil | G | chat G (`actor_chat`) |
| an anonymous poll answer by chat V | nil | V (`voter_chat`) | chat V |
| a button is pressed | who pressed it | the message's chat | who pressed it |

Use `Sender()` for admin checks, bans, rate limits and per-sender state:
keyed by `User()`, every anonymous admin and every channel would be one
user. Like the Bot API's union types, it is a struct with one field set,
and `ID()` is a key for any kind of sender; the state machine keys by it.

```go
switch s := ctx.Sender(); {
case s.Chat != nil:
	err = ctx.BanChatSenderChat(s.Chat.ID)
case s.User != nil:
	err = ctx.BanChatMember(gogram.WithBanChatMemberUserID(s.User.ID))
}
```

Chat ids are `gogram.ID(7)` or `gogram.Username("channel")`; methods
without a generated wrapper go through `client.Call(ctx, "method", params, &result)`
or `gogram.Call[*gogram.Message](ctx, client, "method", params)`.

Context methods return only `error`, which keeps handlers one-liners. When
the result is needed, build the same params and call the client:

```go
msg, err := ctx.Client().SendMessage(ctx.Detached(), ctx.NewSendMessageParams("working…"))
```

`Detached()` is the update's context without cancellation: an API call
started by a handler finishes even while the bot shuts down.

On shutdown (`client.Stop()` or the context passed to `Start` is cancelled)
the updates already received are still handled, but their `ctx` is already
cancelled. Context methods such as `ctx.SendMessage`, `ctx.Reply` and
`ctx.SetState`, and the state filters, use `Detached()` and still work; a
call that takes `ctx` itself (a client method, `fsm.Set(ctx, ...)`, your own
database query) fails with `context.Canceled`.
Pass `ctx.Detached()` to the calls that must finish, with a timeout of your own.

Options are plain closures and cost no allocation:

```go
ctx.SendMessage(text,
	gogram.WithSendMessageParseMode(gogram.ParseModeHTML),
	gogram.WithSendMessageReplyMarkup(kb.ReplyMarkup()),
)
```

A few fields have a default on Telegram's side that is not Go's zero value:
`is_anonymous` of a poll is true unless sent, `cache_time` of an inline
answer is 300, `can_manage_topics` follows `can_pin_messages`, and
`user_is_bot` of a request-users button restricts nothing unless sent. They
are `gogram.Optional[T]`: the zero value is not sent and leaves the choice
to Telegram, `gogram.Some(v)` sends v, false and 0 included. The options
take the plain value:

```go
ctx.SendPoll(question, answers, gogram.WithSendPollIsAnonymous(false))

perms := gogram.ChatPermissions{CanPinMessages: true, CanManageTopics: gogram.Some(false)}
```

## Router

Commands and callback buttons are dispatched with a map lookup, other
routes with filters in registration order; groups share filters and
middleware; filters compose:

```go
admin := router.Group(gogram.FilterChat(adminChatID))
admin.Use(audit)
admin.HandleCommand("/stats", stats, "Usage statistics") // the description goes to setMyCommands

router.HandleOnMessage(onDocument, gogram.FilterPrivate().And(gogram.FilterMessageDocument()))
router.Use(gogram.AutoAnswer()) // answers callback and widget queries the handler did not
router.SetHandlerErr(func(ctx *gogram.Context, err error) { log.Println(err) })

client.SyncCommands(ctx) // publishes every described command
```

`StartWebhook` registers the webhook itself; `Start` removes a webhook
left by a previous deployment when getUpdates reports it.

## Inline keyboards and typed callback data

```go
type Page struct {
	List string
	N    int
}

var pageCB = gogram.NewCallback[Page]("pg") // callback_data: "pg users 2"

kb := gogram.NewInlineKeyboardBuilder().
	Add(pageCB.Button("‹", Page{"users", 1}), pageCB.Button("›", Page{"users", 3})).Row().
	URL("Docs", "https://example.com")

pageCB.Handle(router.RouterGroup, func(ctx *gogram.Context, cq *gogram.CallbackQuery, p Page) error {
	return ctx.EditMessageText(render(p.List, p.N), gogram.WithEditMessageTextReplyMarkup(kb.Markup()))
})
```

Fields are encoded positionally and checked against the 64-byte limit when
the button is built; data from an older build fails with
`ErrInvalidCallbackData` and goes to the error handler.

## Ephemeral replies and widgets

An ephemeral message is shown only to one member of a group, on the shared
timeline. `ctx.ReplyEphemeral` answers the user who pressed a button (in any
chat, the bot needs no admin rights), the sender of an ephemeral command, or,
for a chat administrator bot, any sender; `ctx.Ephemeral()` gives the same
parameters to the other send methods. The callback query still needs an
answer, which `AutoAnswer` sends:

```go
router.HandleOnCallbackQuery(func(ctx *gogram.Context, _ *gogram.CallbackQuery) error {
	return ctx.ReplyEphemeral("Only you can see this")
})
```

Widget queries arrive in `HandleOnWidgetQuery` and `HandleOnSharedWidgetQuery`;
`FilterWidgetQueryData`, `FilterWidgetQuerySignData` and
`FilterWidgetQuerySentTransaction` select by query type, and the Context
methods fill the query, chat and message ids:

```go
router.HandleOnWidgetQuery(func(ctx *gogram.Context, q *gogram.WidgetQuery) error {
	return ctx.EditMessageWidgetData(gogram.WithEditMessageWidgetDataChatData(q.Data))
}, gogram.FilterWidgetQueryData()) // AutoAnswer answers within the 15-second limit
```

## State machine

```go
router.HandleCommand("/register", func(ctx *gogram.Context, _ *gogram.Message) error {
	return errors.Join(ctx.SetState("name"), ctx.SendMessage("Your name?"))
}, "Register")

conv := router.Conversation()

conv.On("name", func(ctx *gogram.Context, m *gogram.Message) error {
	nameKey.Set(ctx, m.Text)
	return errors.Join(ctx.SetState("age"), ctx.SendMessage("Your age?"))
})

conv.On("age", func(ctx *gogram.Context, m *gogram.Message) error {
	return errors.Join(ctx.FinishState(), ctx.SendMessage("Done"))
}, gogram.FilterRegexp(`^\d+$`))

conv.Fallback(func(ctx *gogram.Context, _ *gogram.Message) error {
	return ctx.SendMessage("Please answer the question")
})

client, err := gogram.NewClient(token,
	gogram.WithRouter(router),
	gogram.WithStateStore(gogram.NewMemoryStateStore(gogram.WithTTL(time.Hour))),
	// or sqlstore.New(ctx, sqlstore.PostgreSQL, db, sqlstore.WithTTL(time.Hour), sqlstore.WithCleanupInterval(time.Minute))
)
```

Without `WithStateStore` an in-memory store is used. Commands keep priority
over states, so `/cancel` works anywhere; the state is loaded once per
update however many state routes there are. `ctx.State()`, `FilterState`
and `FilterStateIn` are available outside conversations too.

## Pagination and calendar

`paginator` renders a list as pages of buttons with a navigation row,
`calendar` an inline date picker; both are stateless (the page or month
travels in the callback data) and depend only on `gogram`:

```go
users := paginator.New("users", loadUsers, userButton, paginator.PerPage(8), paginator.Text(title))
users.Handle(router.RouterGroup)

cal := calendar.New("cal", calendar.Min(time.Now()))
cal.Handle(router.RouterGroup, func(ctx *gogram.Context, _ *gogram.CallbackQuery, date time.Time) error {
	return ctx.EditMessageText("Booked " + date.Format("2006-01-02"))
})
```

## Mini Apps

A Mini App calls the bot's own HTTP backend, not the Bot API, and sends
`Telegram.WebApp.initData` along. `webapp.Validate` checks its hash with the
bot token and returns the user who opened the app; `maxAge` bounds how long
a leaked string can be replayed (0 skips the check):

```go
data, err := webapp.Validate(r.Header.Get("X-Init-Data"), botToken, time.Hour)
if err != nil { // webapp.ErrMalformed, ErrInvalid or ErrExpired
	http.Error(w, "unauthorized", http.StatusUnauthorized)
	return
}
// data.User.ID, data.QueryID (for answerWebAppQuery), data.StartParam, ...
```

A service without the bot token checks the Ed25519 signature instead:
`webapp.ValidateThirdParty(initData, botID, webapp.ProductionKey, time.Hour)`.
Data sent with `Telegram.WebApp.sendData` arrives as an ordinary message
with `msg.WebAppData` set; its sender is trustworthy, its content is not.

## Flood control, logging, custom transports

API calls go through a chain of transformers ending in the HTTP transport:

```go
client, err := gogram.NewClient(token,
	gogram.WithRPS(30),                       // global limit, default
	gogram.WithTransformers(
		gogram.Throttle(gogram.ThrottleConfig{}), // 1 msg/s per private chat, 20/min per group
		gogram.Logging(slog.Default(), slog.LevelDebug),
	),
)
```

Transient errors (429 with `retry_after`, 5xx, empty or `EOF` bodies, and
network errors before the request was written in full, such as a refused
connection or a failed TLS handshake) are retried up to five times when the
request body can be rewound. A network error after the request was sent is
returned as is: Telegram may have executed the call, and a retry could send
a message twice. A
`Transformer` is a `func(next Caller) Caller`; tracing, metrics or a mock
fit the same shape. `WithCaller` replaces the transport altogether.

## Testing handlers

```go
rec := tgtest.NewRecorder()
client, _ := gogram.NewClient("123:abc", gogram.WithCaller(rec))

router.Process(tgtest.NewContext(t, client, tgtest.Text(7, "/start")))
// also tgtest.Callback, tgtest.WidgetQuery and tgtest.SharedWidgetQuery

rec.AssertSequence(t, "sendChatAction", "sendMessage")
rec.AssertCalled(t, "sendMessage", tgtest.Match(func(p *gogram.SendMessageParams) bool {
	return p.Text == "Hello"
}))
```

## Text and links

`EscapeMarkdownV2`, `EscapeHTML`, `Message.EntityText(e)` (UTF-16 aware),
`UTF16Len`, `client.StartLink(ctx, "ref")`, `client.StartGroupLink` and
`client.TopicLink(ctx, threadID)` (links built from `client.Me()`).

## Files

```go
file, _ := client.GetFile(ctx, &gogram.GetFileParams{FileID: id})
err := client.DownloadFile(ctx, file, "/tmp/photo.jpg")

_, err = client.SendDocument(ctx, &gogram.SendDocumentParams{
	ChatID:   gogram.ID(7),
	Document: gogram.FromDisk("/data/report.pdf"), // streamed, never buffered; reopened on retry
})
```

`FromDisk`, `FromBytes`, `FromURL` and `FromOpener` (any `func(ctx) (io.ReadCloser, error)`,
e.g. an S3/MinIO/Backblaze `GetObject`) can be retried after a 429 or 5xx;
`FromReader` streams a one-shot reader and fails fast instead. Public URLs
and existing files go as `InputFile{FileURL: url}` / `InputFile{FileID: id}`
without an upload.

## Regenerating the API

`make generate` fetches https://core.telegram.org/bots/api and rewrites
`types.gen.go`, `methods.gen.go`, `context.gen.go` and `router.gen.go`.
Unknown subtypes in a newer Bot API decode to empty values instead of
failing the update.

## License

Apache 2.0, see LICENSE.
