package gogram_test

import (
	"context"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/darxnet/gogram"
)

var attachRef = regexp.MustCompile(`attach://([A-Za-z0-9_]+)`)

// nestedFilesClient checks every request: each attach:// reference in the
// form has its file part, each file part is referenced, and every text in
// want is in the form. It answers with result.
func nestedFilesClient(t *testing.T, result string, want ...string) *gogram.Client {
	t.Helper()

	client, err := gogram.NewClient(testToken, gogram.WithHTTPClient(&http.Client{
		Transport: roundTripperFunc(func(req *http.Request) (*http.Response, error) {
			_, params, err := mime.ParseMediaType(req.Header.Get("Content-Type"))
			if err != nil {
				t.Errorf("content type: %v", err)
			}

			form, err := multipart.NewReader(req.Body, params["boundary"]).ReadForm(1 << 20)
			if err != nil {
				return nil, err
			}

			var text strings.Builder
			for name, values := range form.Value {
				for _, v := range values {
					text.WriteString(name + "=" + v + "\n")
				}
			}

			var refs []string
			for _, m := range attachRef.FindAllStringSubmatch(text.String(), -1) {
				refs = append(refs, m[1])
				if len(form.File[m[1]]) != 1 {
					t.Errorf("attach://%s has no file part", m[1])
				}
			}

			for name := range form.File {
				if !slices.Contains(refs, name) {
					t.Errorf("file part %s is not referenced", name)
				}
			}

			for _, w := range want {
				if !strings.Contains(text.String(), w) {
					t.Errorf("form misses %q:\n%s", w, text.String())
				}
			}

			resp := testResponse{OK: true, Result: []byte(result)}

			return jsonHTTPResponse(t, &resp), nil
		}),
	}))
	if err != nil {
		t.Fatal(err)
	}

	return client
}

func upload(name string) gogram.InputFile {
	return gogram.FromOpener(name, func(context.Context) (io.ReadCloser, error) {
		return io.NopCloser(strings.NewReader("data")), nil
	})
}

// Files inside JSON parameters go as file_id, URL or attach:// to their
// own file part, in every method that has them.
func TestMultipart_NestedFiles(t *testing.T) {
	t.Parallel()

	const (
		message = `{"message_id":1,"date":1,"chat":{"id":7,"type":"private"}}`
		fileID  = `"AgAC"`
		url     = `"https://example.com/p.jpg"`
	)

	chat := gogram.ChatID{ID: 7}

	tests := []struct {
		name   string
		result string
		want   []string
		call   func(c *gogram.Client) error
	}{
		{
			name: "sendMediaGroup", result: "[" + message + "]", want: []string{fileID, url, `"attach://`},
			call: func(c *gogram.Client) error {
				thumb := upload("t.jpg")
				_, err := c.SendMediaGroup(t.Context(), &gogram.SendMediaGroupParams{ChatID: chat, Media: []gogram.InputMedia{
					{InputMediaPhoto: &gogram.InputMediaPhoto{Media: gogram.InputFile{FileID: "AgAC"}}},
					{InputMediaPhoto: &gogram.InputMediaPhoto{Media: gogram.InputFile{FileURL: "https://example.com/p.jpg"}}},
					{InputMediaVideo: &gogram.InputMediaVideo{Media: upload("v.mp4"), Thumbnail: &thumb}},
					{InputMediaDocument: &gogram.InputMediaDocument{Media: upload("d.txt")}},
				}})

				return err
			},
		},
		{
			name: "editMessageMedia file_id", result: message, want: []string{fileID},
			call: func(c *gogram.Client) error {
				_, err := c.EditMessageMedia(t.Context(), &gogram.EditMessageMediaParams{ChatID: chat, MessageID: 1,
					Media: gogram.InputMedia{InputMediaPhoto: &gogram.InputMediaPhoto{Media: gogram.InputFile{FileID: "AgAC"}}}})

				return err
			},
		},
		{
			// The file_id wins: the file is not uploaded next to it.
			name: "editMessageMedia file_id next to upload", result: message, want: []string{fileID},
			call: func(c *gogram.Client) error {
				media := upload("p.jpg")
				media.FileID = "AgAC"

				_, err := c.EditMessageMedia(t.Context(), &gogram.EditMessageMediaParams{ChatID: chat, MessageID: 1,
					Media: gogram.InputMedia{InputMediaPhoto: &gogram.InputMediaPhoto{Media: media}}})

				return err
			},
		},
		{
			name: "editMessageMedia upload", result: message, want: []string{`"attach://`},
			call: func(c *gogram.Client) error {
				_, err := c.EditMessageMedia(t.Context(), &gogram.EditMessageMediaParams{ChatID: chat, MessageID: 1,
					Media: gogram.InputMedia{InputMediaPhoto: &gogram.InputMediaPhoto{Media: upload("p.jpg")}}})

				return err
			},
		},
		{
			name: "sendPaidMedia", result: message, want: []string{fileID, `"attach://`},
			call: func(c *gogram.Client) error {
				media := []gogram.InputPaidMedia{
					{InputPaidMediaPhoto: &gogram.InputPaidMediaPhoto{Media: gogram.InputFile{FileID: "AgAC"}}},
					{InputPaidMediaPhoto: &gogram.InputPaidMediaPhoto{Media: upload("p.jpg")}},
				}

				_, err := c.SendPaidMedia(t.Context(), &gogram.SendPaidMediaParams{ChatID: chat, StarCount: 1, Media: media})

				return err
			},
		},
		{
			name: "setMyProfilePhoto", result: "true", want: []string{`"attach://`},
			call: func(c *gogram.Client) error {
				_, err := c.SetMyProfilePhoto(t.Context(), &gogram.SetMyProfilePhotoParams{
					Photo: gogram.InputProfilePhoto{InputProfilePhotoStatic: &gogram.InputProfilePhotoStatic{Photo: upload("p.jpg")}}})

				return err
			},
		},
		{
			name: "addStickerToSet", result: "true", want: []string{fileID},
			call: func(c *gogram.Client) error {
				sticker := gogram.InputSticker{
					Sticker: gogram.InputFile{FileID: "AgAC"}, Format: "static", EmojiList: []string{"🙂"},
				}

				_, err := c.AddStickerToSet(t.Context(), &gogram.AddStickerToSetParams{UserID: 7, Name: "s", Sticker: sticker})

				return err
			},
		},
		{
			name: "addStickerToSet upload", result: "true", want: []string{`"attach://`},
			call: func(c *gogram.Client) error {
				sticker := gogram.InputSticker{Sticker: upload("s.webp"), Format: "static", EmojiList: []string{"🙂"}}

				_, err := c.AddStickerToSet(t.Context(), &gogram.AddStickerToSetParams{UserID: 7, Name: "s", Sticker: sticker})

				return err
			},
		},
		{
			name: "replaceStickerInSet upload", result: "true", want: []string{`"attach://`},
			call: func(c *gogram.Client) error {
				sticker := gogram.InputSticker{Sticker: upload("s.webp"), Format: "static", EmojiList: []string{"🙂"}}

				_, err := c.ReplaceStickerInSet(t.Context(), &gogram.ReplaceStickerInSetParams{
					UserID: 7, Name: "s", OldSticker: "old", Sticker: sticker})

				return err
			},
		},
		{
			name: "createNewStickerSet upload", result: "true", want: []string{`"attach://`},
			call: func(c *gogram.Client) error {
				sticker := gogram.InputSticker{Sticker: upload("s.webp"), Format: "static", EmojiList: []string{"🙂"}}

				_, err := c.CreateNewStickerSet(t.Context(), &gogram.CreateNewStickerSetParams{
					UserID: 7, Name: "s", Title: "t", Stickers: []gogram.InputSticker{sticker, sticker}})

				return err
			},
		},
		{
			name: "postStory", result: `{"chat":{"id":7,"type":"private"},"id":1}`, want: []string{`"attach://`},
			call: func(c *gogram.Client) error {
				_, err := c.PostStory(t.Context(), &gogram.PostStoryParams{BusinessConnectionID: "b", ActivePeriod: 86400,
					Content: gogram.InputStoryContent{InputStoryContentPhoto: &gogram.InputStoryContentPhoto{Photo: upload("p.jpg")}}})

				return err
			},
		},
		{
			name: "sendPoll explanation media", result: message, want: []string{url},
			call: func(c *gogram.Client) error {
				_, err := c.SendPoll(t.Context(), &gogram.SendPollParams{ChatID: chat, Question: "q",
					Options: []gogram.InputPollOption{{Text: "a"}, {Text: "b"}},
					ExplanationMedia: &gogram.InputPollMedia{InputMediaPhoto: &gogram.InputMediaPhoto{
						Media: gogram.InputFile{FileURL: "https://example.com/p.jpg"}}}})

				return err
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if err := tt.call(nestedFilesClient(t, tt.result, tt.want...)); err != nil {
				t.Fatal(err)
			}
		})
	}
}
