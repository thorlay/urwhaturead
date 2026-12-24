package newsletter

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/textproto"
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/PuerkitoBio/goquery"
	"golang.org/x/net/html/charset"

	"quick/internal/textclean"
)

const MaxInboundBytes = 2 << 20

var mailURL = regexp.MustCompile(`https?://[^\s<>"\[\]]+`)
var youtubeID = regexp.MustCompile(`^[A-Za-z0-9_-]{11}$`)
var mailAddress = regexp.MustCompile(`(?i)[a-z0-9.!#$%&'*+/=?^_\x60{|}~-]+@[a-z0-9.-]+\.[a-z]{2,}`)
var forwardDivider = regexp.MustCompile(`(?im)^[-– ]*(?:forwarded message|original message|转发的邮件|转发邮件|原始邮件)[-– ]*$`)
var forwardHeading = regexp.MustCompile(`(?i)^\s*(?:fwd?|转发|轉寄)\s*[:：]\s*`)
var inlinedHeader = regexp.MustCompile(`(?i)^\s*(?:from|date|sent|subject|to|cc|reply-to|发件人|日期|发送时间|主题|收件人|抄送)\s*[:：]`)

type MailLink struct {
	Label string `json:"label"`
	URL   string `json:"url"`
}

type MailIssue struct {
	Subject string     `json:"subject"`
	Text    string     `json:"text"`
	Links   []MailLink `json:"links"`
}

type extractedMail struct {
	plain, markup string
	forwarded     *mail.Message
}

// ParseForwardedMail extracts only newsletter text and usable hyperlinks. It
// never fetches resources, opens attachments other than a forwarded .eml, or
// retains transport headers, tracking parameters or email addresses.
func ParseForwardedMail(raw []byte) (MailIssue, error) {
	if len(raw) > MaxInboundBytes {
		return MailIssue{}, errors.New("email is too large")
	}
	msg, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		return MailIssue{}, errors.New("invalid message format")
	}
	var parts extractedMail
	for depth := 0; depth < 4; depth++ {
		parts = extractMailPart(textproto.MIMEHeader(msg.Header), msg.Body, 0)
		if parts.forwarded == nil {
			break
		}
		msg = parts.forwarded
	}
	decoder := mime.WordDecoder{CharsetReader: charset.NewReaderLabel}
	subject, err := decoder.DecodeHeader(msg.Header.Get("Subject"))
	if err != nil {
		subject = msg.Header.Get("Subject")
	}
	for forwardHeading.MatchString(subject) {
		subject = forwardHeading.ReplaceAllString(subject, "")
	}
	issue := MailIssue{Subject: trimBytes(normalizedText(removeAddressesAndURLs(subject)), 280)}
	if issue.Subject == "" {
		issue.Subject = "转发的 Newsletter"
	}
	text := parts.plain
	if parts.markup != "" {
		if doc, err := goquery.NewDocumentFromReader(strings.NewReader(parts.markup)); err == nil {
			root := doc.Find("body")
			if quote := root.Find(".gmail_quote").First(); quote.Length() != 0 {
				root = quote
			}
			root.Find("head,script,style,noscript,svg,iframe,img,form,footer,.gmail_attr, [hidden]").Remove()
			root.Find("a[href]").Each(func(_ int, anchor *goquery.Selection) {
				href, _ := anchor.Attr("href")
				if reference := issue.addLink(anchor.Text(), href); reference > 0 {
					anchor.AfterHtml(fmt.Sprintf(" [链接 %d] ", reference))
				}
			})
			if markup, err := root.Html(); err == nil {
				text = textclean.NormalizeFromHTMLBlock(markup)
			}
		}
	}
	if divider := forwardDivider.FindStringIndex(text); divider != nil {
		text = text[divider[1]:]
	}
	var lines []string
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(line), ">"))
		if line == "" || inlinedHeader.MatchString(line) || isMailAction(line) {
			continue
		}
		for _, href := range mailURL.FindAllString(line, 12) {
			if reference := issue.addLink(mailURL.ReplaceAllString(line, ""), strings.TrimRight(href, ".,;:!?)}。；，")); reference > 0 {
				line = strings.Replace(line, href, fmt.Sprintf(" [链接 %d] ", reference), 1)
			}
		}
		if line = normalizedText(removeAddressesAndURLs(line)); line != "" {
			lines = append(lines, line)
		}
	}
	issue.Text = trimBytes(strings.Join(lines, "\n"), 96<<10)
	if utf8.RuneCountInString(issue.Text) < 20 {
		return MailIssue{}, errors.New("email contains too little readable newsletter text")
	}
	return issue, nil
}

func extractMailPart(header textproto.MIMEHeader, r io.Reader, depth int) extractedMail {
	if depth > 12 {
		return extractedMail{}
	}
	media, params, _ := mime.ParseMediaType(header.Get("Content-Type"))
	switch strings.ToLower(header.Get("Content-Transfer-Encoding")) {
	case "base64":
		r = base64.NewDecoder(base64.StdEncoding, r)
	case "quoted-printable":
		r = quotedprintable.NewReader(r)
	}
	if strings.HasPrefix(media, "multipart/") && params["boundary"] != "" {
		reader := multipart.NewReader(r, params["boundary"])
		var result extractedMail
		for count := 0; count < 80; count++ {
			part, err := reader.NextRawPart()
			if err != nil {
				break
			}
			child := extractMailPart(part.Header, part, depth+1)
			part.Close()
			if child.forwarded != nil {
				return child
			}
			if result.markup == "" {
				result.markup = child.markup
			}
			if result.plain == "" {
				result.plain = child.plain
			}
		}
		return result
	}
	if media == "message/rfc822" || media == "message/global" {
		data, _ := io.ReadAll(io.LimitReader(r, MaxInboundBytes))
		msg, _ := mail.ReadMessage(bytes.NewReader(data))
		return extractedMail{forwarded: msg}
	}
	disposition, _, _ := mime.ParseMediaType(header.Get("Content-Disposition"))
	if disposition == "attachment" || (media != "" && media != "text/plain" && media != "text/html") {
		return extractedMail{}
	}
	if label := params["charset"]; label != "" && !strings.EqualFold(label, "utf-8") {
		if decoded, err := charset.NewReaderLabel(label, r); err == nil {
			r = decoded
		}
	}
	data, _ := io.ReadAll(io.LimitReader(r, MaxInboundBytes))
	value := strings.ToValidUTF8(string(data), "")
	if media == "text/html" {
		return extractedMail{markup: value}
	}
	return extractedMail{plain: value}
}

func removeAddressesAndURLs(value string) string {
	return mailAddress.ReplaceAllString(mailURL.ReplaceAllString(value, ""), "")
}

func isMailAction(value string) bool {
	value = strings.ToLower(strings.TrimSpace(value))
	for _, label := range []string{"unsubscribe", "manage preferences", "manage your subscription", "email preferences", "update your preferences", "sign in", "log in", "magic link", "forward to a friend", "取消订阅", "退订", "管理订阅"} {
		if strings.HasPrefix(value, label) {
			return true
		}
	}
	return false
}

func (issue *MailIssue) addLink(label, raw string) int {
	if len(issue.Links) >= 30 || len(raw) > 2500 || isMailAction(label) {
		return 0
	}
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.User != nil || parsed.Port() != "" {
		return 0
	}
	host := strings.ToLower(strings.TrimSuffix(parsed.Hostname(), "."))
	if !strings.Contains(host, ".") || net.ParseIP(host) != nil || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") {
		return 0
	}
	path := strings.ToLower(parsed.Path)
	for _, token := range []string{"unsubscribe", "preferences", "magic-link", "/login", "/signin", "/verify", "/activate", "/reset-password", "/account", "/redirect", "/click", "/track", "/ss/c/"} {
		if strings.Contains(path, token) {
			return 0
		}
	}
	for _, prefix := range []string{"click.", "link.", "links.", "track.", "tracking.", "email.", "t."} {
		if strings.HasPrefix(host, prefix) {
			return 0
		}
	}
	parsed.Host = host
	query := parsed.Query()
	parsed.RawQuery = ""
	if (host == "www.youtube.com" || host == "youtube.com") && parsed.Path == "/watch" && youtubeID.MatchString(query.Get("v")) {
		parsed.RawQuery = url.Values{"v": {query.Get("v")}}.Encode()
	}
	parsed.ForceQuery = false
	parsed.Fragment = ""
	value := parsed.String()
	for i, link := range issue.Links {
		if link.URL == value {
			return i + 1
		}
	}
	label = trimBytes(normalizedText(removeAddressesAndURLs(label)), 200)
	if label == "" {
		label = host
	}
	issue.Links = append(issue.Links, MailLink{Label: label, URL: value})
	return len(issue.Links)
}

func trimBytes(value string, limit int) string {
	if len(value) <= limit {
		return value
	}
	for limit > 0 && !utf8.RuneStart(value[limit]) {
		limit--
	}
	return value[:limit]
}
