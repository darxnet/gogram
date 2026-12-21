package main

import (
	"strings"
	"testing"
)

func TestParseDescription_EmojiImg(t *testing.T) {
	t.Parallel()

	const page = `<p>Substrings “<img class="emoji" src="//telegram.org/img/emoji/40/E2AD90.png" ` +
		`alt="⭐" />” and “XTR”</p>`

	root := parseHTML(strings.NewReader(page))

	got := parseDescription(findNodes(root, "p")...)
	if want := "\n// Substrings “⭐” and “XTR”"; got != want {
		t.Fatalf("parseDescription = %q, want %q", got, want)
	}
}

func TestParseVersion(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name, page, want string
	}{
		{
			name: "newest of several releases",
			page: `<h4>November 22, 2026</h4><p><strong>Bot API 10.5</strong></p>` +
				`<h4>October 1, 2026</h4><p><strong>Bot API 10.4</strong></p>`,
			want: "10.5",
		},
		{
			name: "other bold text first",
			page: `<p><strong>Note</strong> see below</p><p><strong>Bot API 9.0</strong></p>`,
			want: "9.0",
		},
		{
			name: "no release heading",
			page: `<p><strong>Bot API</strong> is great, see Bot API 10.5</p>`,
			want: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := parseVersion(parseHTML(strings.NewReader(tt.page))); got != tt.want {
				t.Fatalf("parseVersion: got %q, want %q", got, tt.want)
			}
		})
	}
}
