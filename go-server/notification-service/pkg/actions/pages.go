package actions

import (
	"bytes"
	"fmt"
	"html/template"
)

// Page is what one answer shows. The text is plain, sentence-case copy; the title and the
// button label are escaped by html/template.
type Page struct {
	Heading string
	Message string
	// Title is the notification's title, shown on the confirmation page.
	Title string
	// Label is the action's button text.
	Label string
	// CSRF, when set, makes the page a confirmation: a form that posts back to the same URL.
	CSRF string
	// ViewURL, when set, is linked after the action is done.
	ViewURL string
}

// InvalidPage is the page for a malformed, forged, unknown or foreign link (404).
func InvalidPage() Page {
	return Page{Heading: "This link isn't valid", Message: "It may be mistyped, or the notification is gone."}
}

// ExpiredPage is the page for an expired link (410).
func ExpiredPage() Page {
	return Page{Heading: "This link has expired", Message: "Open the notification in the app to act on it."}
}

// ForbiddenPage is the page for a missing or wrong CSRF value (403).
func ForbiddenPage() Page {
	return Page{Heading: "This form isn't valid", Message: "Go back to the link and try again."}
}

// BadRequestPage is the page for an unreadable form (400).
func BadRequestPage() Page {
	return Page{Heading: "This request couldn't be read", Message: "Go back to the link and try again."}
}

// TooLargePage is the page for a form over MaxFormBytes (413).
func TooLargePage() Page {
	return Page{Heading: "This request is too large", Message: "Go back to the link and try again."}
}

// UnavailablePage is the page for callbacks that are not configured (503). The link still works later.
func UnavailablePage() Page {
	return Page{Heading: "This can't be done right now", Message: "Try the link again later. Nothing was changed."}
}

// FailedPage is the page for a store failure (500). The link still works.
func FailedPage() Page {
	return Page{Heading: "Something went wrong", Message: "Nothing was changed. Try the link again."}
}

// AlreadyDonePage is the page for a used link.
func AlreadyDonePage(viewURL string) Page {
	return Page{Heading: "This was already done", Message: "Nothing more was sent.", ViewURL: viewURL}
}

// ConfirmPage is the page for a valid, unused link: the action and a form to confirm it.
func ConfirmPage(label, title, csrf string) Page {
	return Page{Heading: label, Message: "Confirm to go ahead.", Title: title, Label: label, CSRF: csrf}
}

// DonePage is the page after acting.
func DonePage(label, viewURL string) Page {
	return Page{Heading: "Done", Message: label + " was sent.", ViewURL: viewURL}
}

const pageHTML = `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="referrer" content="no-referrer">
<title>{{.Heading}}</title>
<style>
body{font-family:system-ui,sans-serif;max-width:32rem;margin:3rem auto;padding:0 1rem;color:#1a1a1a}
h1{font-size:1.4rem}
.title{font-weight:600}
button{font:inherit;padding:.6rem 1.2rem;border:0;border-radius:.4rem;background:#1a56db;color:#fff;cursor:pointer}
a{color:#1a56db}
</style>
</head>
<body>
<h1>{{.Heading}}</h1>
{{if .Title}}<p class="title">{{.Title}}</p>{{end}}
<p>{{.Message}}</p>
{{if .CSRF}}<form method="POST">
<input type="hidden" name="csrf" value="{{.CSRF}}">
<button type="submit">{{.Label}}</button>
</form>{{end}}
{{if .ViewURL}}<p><a href="{{.ViewURL}}" rel="noreferrer noopener">View the notification</a></p>{{end}}
</body>
</html>
`

// Pages renders Page values. The form has no action attribute, so it posts back to the URL it was
// served from; a public base URL with a path prefix keeps working behind a proxy that strips it.
type Pages struct{ tpl *template.Template }

// NewPages parses the page template.
func NewPages() (*Pages, error) {
	tpl, err := template.New("page").Parse(pageHTML)
	if err != nil {
		return nil, fmt.Errorf("parse action page: %w", err)
	}
	return &Pages{tpl: tpl}, nil
}

// Render returns the HTML of p.
func (p *Pages) Render(page Page) ([]byte, error) {
	var buf bytes.Buffer
	if err := p.tpl.Execute(&buf, page); err != nil {
		return nil, fmt.Errorf("render action page: %w", err)
	}
	return buf.Bytes(), nil
}
