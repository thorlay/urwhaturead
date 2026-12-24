package newsletter

import (
	"strings"
	"testing"
)

func TestForwardedNewsletterKeepsOnlyEditorialTextAndDirectLinks(t *testing.T) {
	raw := strings.Join([]string{
		"From: User <reader@example.com>", "To: private@example.com", "Subject: Fwd: AI Weekly 12", "Content-Type: text/html; charset=utf-8", "",
		`<body>My forwarding note <div class="gmail_quote"><p class="gmail_attr">From: reader@example.com</p>`,
		`<h2>Models get cheaper</h2><p>The provider has reduced its input-token prices after releasing the new model.</p>`,
		`<a href="https://news.example.com/models?utm_source=mail&subscriber=private-value">Release coverage</a>`,
		`<a href="https://news.example.com/account/passwordless?token=private-secret">Account</a>`,
		`<a href="https://click.mailservice.com/track/opaque-private-token">Click here</a>`,
		`<a href="https://news.example.com/unsubscribe?secret=hidden">Unsubscribe</a>`,
		`<img src="https://news.example.com/private-open-pixel"><p>Sent to reader@example.com</p></div></body>`,
	}, "\r\n")
	issue, err := ParseForwardedMail([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	if issue.Subject != "AI Weekly 12" || !strings.Contains(issue.Text, "Models get cheaper") || !strings.Contains(issue.Text, "[链接 1]") {
		t.Fatalf("unexpected extracted issue: %#v", issue)
	}
	if strings.Contains(issue.Text, "example.com") || strings.Contains(issue.Text, "My forwarding note") || len(issue.Links) != 1 || issue.Links[0].URL != "https://news.example.com/models" {
		t.Fatalf("forwarding or subscription details leaked into the issue: %#v", issue)
	}
}

func TestAttachedOriginalWinsOverForwardingNote(t *testing.T) {
	raw := strings.Join([]string{
		"From: User <reader@example.com>", "Subject: Fwd: renamed", `Content-Type: multipart/mixed; boundary="outside"`, "",
		"--outside", "Content-Type: text/plain", "", "Do not include this forwarding note.",
		"--outside", "Content-Type: message/rfc822", "Content-Disposition: attachment", "",
		"Subject: AI Weekly 13", "Content-Type: text/plain; charset=UTF-8", "Content-Transfer-Encoding: quoted-printable", "",
		"Company =E2=80=99s new product is running in a limited launch.", "https://news.example.org/publication?utm_campaign=mail", "--outside--", "",
	}, "\r\n")
	issue, err := ParseForwardedMail([]byte(raw))
	if err != nil || issue.Subject != "AI Weekly 13" || !strings.Contains(issue.Text, "’s new product") || len(issue.Links) != 1 || strings.Contains(issue.Text, "forwarding note") {
		t.Fatalf("original email was not extracted: %#v, %v", issue, err)
	}
}
