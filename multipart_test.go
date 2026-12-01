package gogram_test

import (
	"context"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/darxnet/gogram"
)

// uploadServer answers the first request with 429 (retry after 1 s) and
// the rest with success, recording the uploaded file content each time.
func uploadServer(t *testing.T, uploads *[]string) *http.Client {
	t.Helper()

	var calls atomic.Int32

	return &http.Client{Transport: roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		_, params, err := mime.ParseMediaType(req.Header.Get("Content-Type"))
		if err != nil {
			t.Errorf("content type: %v", err)
		}

		// A body error (Open failed) is reported by the transport, as net/http does.
		form, err := multipart.NewReader(req.Body, params["boundary"]).ReadForm(1 << 20)
		if err != nil {
			return nil, err
		}

		f, err := form.File["document"][0].Open()
		if err != nil {
			return nil, err
		}

		content, _ := io.ReadAll(f)
		_ = f.Close()

		*uploads = append(*uploads, string(content))

		if calls.Add(1) == 1 {
			resp := testResponse{OK: false, ErrorCode: http.StatusTooManyRequests, Description: "retry",
				Parameters: &gogram.ResponseParameters{RetryAfter: 1}}

			return jsonHTTPResponse(t, &resp), nil
		}

		resp := testResponse{OK: true, Result: []byte(`{"message_id":1,"date":1,"chat":{"id":7,"type":"private"}}`)}

		return jsonHTTPResponse(t, &resp), nil
	})}
}

func TestMultipart_RetryReopensFile(t *testing.T) {
	t.Parallel()

	var (
		uploads []string
		opens   atomic.Int32
	)

	client, err := gogram.NewClient(testToken, gogram.WithHTTPClient(uploadServer(t, &uploads)))
	if err != nil {
		t.Fatal(err)
	}

	doc := gogram.FromOpener("a.txt", func(context.Context) (io.ReadCloser, error) {
		opens.Add(1)
		return io.NopCloser(strings.NewReader("payload")), nil
	})

	msg, err := client.SendDocument(t.Context(), &gogram.SendDocumentParams{ChatID: gogram.ChatID{ID: 7}, Document: doc})
	if err != nil || msg == nil || msg.MessageID != 1 {
		t.Fatalf("SendDocument = %+v, %v", msg, err)
	}

	if opens.Load() != 2 || len(uploads) != 2 || uploads[0] != "payload" || uploads[1] != "payload" {
		t.Fatalf("opens = %d, uploads = %q; want the file streamed twice", opens.Load(), uploads)
	}
}

func TestMultipart_OneShotReaderIsNotRetried(t *testing.T) {
	t.Parallel()

	var uploads []string

	client, err := gogram.NewClient(testToken, gogram.WithHTTPClient(uploadServer(t, &uploads)))
	if err != nil {
		t.Fatal(err)
	}

	doc := gogram.FromReader("a.txt", strings.NewReader("once"))

	_, err = client.SendDocument(t.Context(), &gogram.SendDocumentParams{ChatID: gogram.ChatID{ID: 7}, Document: doc})
	if !errors.Is(err, gogram.ErrBodyNotRewindable) || !errors.Is(err, gogram.ErrTooManyRequests) {
		t.Fatalf("err = %v, want ErrBodyNotRewindable joined with the retryable error", err)
	}

	if len(uploads) != 1 || uploads[0] != "once" {
		t.Fatalf("uploads = %q", uploads)
	}
}

func TestMultipart_OpenErrorSurfaces(t *testing.T) {
	t.Parallel()

	var uploads []string

	client, err := gogram.NewClient(testToken, gogram.WithHTTPClient(uploadServer(t, &uploads)))
	if err != nil {
		t.Fatal(err)
	}

	doc := gogram.FromOpener("a.txt", func(context.Context) (io.ReadCloser, error) { return nil, errDenied })

	_, err = client.SendDocument(t.Context(), &gogram.SendDocumentParams{ChatID: gogram.ChatID{ID: 7}, Document: doc})
	if !errors.Is(err, errDenied) {
		t.Fatalf("err = %v, want the Open error", err)
	}
}

func TestFromBytesAndDisk(t *testing.T) {
	t.Parallel()

	f := gogram.FromBytes("b.bin", []byte{1, 2, 3})

	rc, err := f.Open(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	data, _ := io.ReadAll(rc)
	if len(data) != 3 || f.FileName != "b.bin" {
		t.Fatalf("FromBytes = %v %q", data, f.FileName)
	}

	if d := gogram.FromDisk("/tmp/dir/report.pdf"); d.FileName != "report.pdf" || d.Open == nil {
		t.Fatalf("FromDisk = %+v", d)
	}
}

var (
	errNoGetBody    = errors.New("request has no GetBody")
	errProxyDropped = errors.New("proxy dropped the connection")
)

// replayingClient mimics a transport that retries on its own: each
// attempt takes a fresh body from GetBody, and the first one fails after
// sending the form.
func replayingClient(t *testing.T, uploads *[]string) *http.Client {
	t.Helper()

	return &http.Client{Transport: roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		if req.GetBody == nil {
			return nil, errNoGetBody
		}

		_, params, err := mime.ParseMediaType(req.Header.Get("Content-Type"))
		if err != nil {
			return nil, err
		}

		var errs []error

		for attempt := range 2 {
			body, err := req.GetBody()
			if err != nil {
				return nil, errors.Join(append(errs, err)...)
			}

			if attempt == 0 {
				// The whole form went out, so the file was opened and read.
				_, _ = io.Copy(io.Discard, body)
				errs = append(errs, errProxyDropped)

				continue
			}

			form, err := multipart.NewReader(body, params["boundary"]).ReadForm(1 << 20)
			if err != nil {
				return nil, err
			}

			f, err := form.File["document"][0].Open()
			if err != nil {
				return nil, err
			}

			content, _ := io.ReadAll(f)
			_ = f.Close()

			*uploads = append(*uploads, string(content))
		}

		resp := testResponse{OK: true, Result: []byte(`{"message_id":1,"date":1,"chat":{"id":7,"type":"private"}}`)}

		return jsonHTTPResponse(t, &resp), nil
	})}
}

func TestMultipart_GetBodyReplaysOpener(t *testing.T) {
	t.Parallel()

	var (
		uploads []string
		opens   atomic.Int32
	)

	client, err := gogram.NewClient(testToken, gogram.WithHTTPClient(replayingClient(t, &uploads)))
	if err != nil {
		t.Fatal(err)
	}

	doc := gogram.FromOpener("a.txt", func(context.Context) (io.ReadCloser, error) {
		opens.Add(1)
		return io.NopCloser(strings.NewReader("payload")), nil
	})

	msg, err := client.SendDocument(t.Context(), &gogram.SendDocumentParams{ChatID: gogram.ChatID{ID: 7}, Document: doc})
	if err != nil || msg == nil || msg.MessageID != 1 {
		t.Fatalf("SendDocument = %+v, %v", msg, err)
	}

	if opens.Load() != 2 || len(uploads) != 1 || uploads[0] != "payload" {
		t.Fatalf("opens = %d, uploads = %q; want two opens and one complete upload", opens.Load(), uploads)
	}
}

func TestMultipart_GetBodyRefusesConsumedReader(t *testing.T) {
	t.Parallel()

	var uploads []string

	client, err := gogram.NewClient(testToken, gogram.WithHTTPClient(replayingClient(t, &uploads)))
	if err != nil {
		t.Fatal(err)
	}

	doc := gogram.FromReader("a.txt", strings.NewReader("once"))

	_, err = client.SendDocument(t.Context(), &gogram.SendDocumentParams{ChatID: gogram.ChatID{ID: 7}, Document: doc})
	if !errors.Is(err, gogram.ErrBodyNotRewindable) {
		t.Fatalf("err = %v, want ErrBodyNotRewindable", err)
	}

	if len(uploads) != 0 {
		t.Fatalf("uploads = %q, want none", uploads)
	}
}

// TestMultipart_StaleAttemptCannotStealRetry covers a transport that keeps
// reading the body of an abandoned attempt, as the net/http write loop can
// after a deadline: those reads must not consume the retry's stream, or the
// retry reaches Telegram without its first fields ("chat_id is empty").
func TestMultipart_StaleAttemptCannotStealRetry(t *testing.T) {
	t.Parallel()

	var (
		calls atomic.Int32
		stale io.Reader
		form  *multipart.Form
	)

	hc := &http.Client{Transport: roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		if calls.Add(1) == 1 {
			// The first attempt sends a little, then the server gives up on it.
			stale = req.Body
			_, _ = req.Body.Read(make([]byte, 16))

			resp := testResponse{OK: false, ErrorCode: http.StatusTooManyRequests, Description: "retry",
				Parameters: &gogram.ResponseParameters{RetryAfter: 1}}

			return jsonHTTPResponse(t, &resp), nil
		}

		// The abandoned attempt reads once more while the retry starts, and
		// its late Close must not stop the retry either.
		if n, err := stale.Read(make([]byte, 64)); n != 0 || err == nil {
			t.Errorf("stale Read = %d, %v; want an error", n, err)
		}

		if c, ok := stale.(io.Closer); ok {
			_ = c.Close()
		}

		_, params, err := mime.ParseMediaType(req.Header.Get("Content-Type"))
		if err != nil {
			return nil, err
		}

		form, err = multipart.NewReader(req.Body, params["boundary"]).ReadForm(1 << 20)
		if err != nil {
			return nil, err
		}

		resp := testResponse{OK: true, Result: []byte(`{"message_id":1,"date":1,"chat":{"id":7,"type":"private"}}`)}

		return jsonHTTPResponse(t, &resp), nil
	})}

	client, err := gogram.NewClient(testToken, gogram.WithHTTPClient(hc))
	if err != nil {
		t.Fatal(err)
	}

	doc := gogram.FromBytes("a.txt", []byte("payload"))

	_, err = client.SendDocument(t.Context(), &gogram.SendDocumentParams{ChatID: gogram.ChatID{ID: 7}, Document: doc})
	if err != nil {
		t.Fatalf("SendDocument: %v", err)
	}

	if got := form.Value["chat_id"]; len(got) != 1 || got[0] != "7" {
		t.Fatalf("retry chat_id = %q, want [7]", got)
	}

	if len(form.File["document"]) != 1 {
		t.Fatalf("retry has no document")
	}
}

var errOpenedFileID = errors.New("opened a file sent by file_id")

// A file sent by file_id or URL goes into the form as a text field, before
// any upload: the field used to be left out, so Telegram got no file.
func TestMultipart_FileIDAndURLAreTextFields(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		photo gogram.InputFile
		want  string
	}{
		{name: "file_id", photo: gogram.InputFile{FileID: "AgAC"}, want: "AgAC"},
		{name: "url", photo: gogram.InputFile{FileURL: "https://example.com/p.jpg"}, want: "https://example.com/p.jpg"},
		{
			name: "file_id before upload",
			photo: gogram.InputFile{FileID: "AgAC", Open: func(context.Context) (io.ReadCloser, error) {
				return nil, errOpenedFileID
			}},
			want: "AgAC",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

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

					if got := form.Value["photo"]; len(got) != 1 || got[0] != tt.want {
						t.Errorf("photo field = %q, want %q", got, tt.want)
					}
					if len(form.File) != 0 {
						t.Errorf("uploaded %d files", len(form.File))
					}

					resp := testResponse{OK: true, Result: []byte(`{"message_id":1,"date":1,"chat":{"id":7,"type":"private"}}`)}

					return jsonHTTPResponse(t, &resp), nil
				}),
			}))
			if err != nil {
				t.Fatal(err)
			}

			_, err = client.SendPhoto(t.Context(), &gogram.SendPhotoParams{ChatID: gogram.ChatID{ID: 7}, Photo: tt.photo})
			if err != nil {
				t.Fatal(err)
			}
		})
	}
}
