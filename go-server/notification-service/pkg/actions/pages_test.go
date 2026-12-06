package actions

import (
	"html"
	"strings"
	"testing"
)

func TestPagesEscapeAndTheFormHasNoAction(t *testing.T) {
	p, err := NewPages()
	if err != nil {
		t.Fatal(err)
	}
	out, err := p.Render(ConfirmPage("Mark done", `<script>alert("x")</script>`, "abc123"))
	if err != nil {
		t.Fatal(err)
	}
	body := string(out)
	if strings.Contains(body, "<script>") || !strings.Contains(body, "&lt;script&gt;") {
		t.Fatalf("the title was not escaped: %s", body)
	}
	if !strings.Contains(body, `<form method="POST">`) || strings.Contains(body, "action=") {
		t.Fatalf("the form must post back to the current URL with no action attribute: %s", body)
	}
	if !strings.Contains(body, `name="csrf" value="abc123"`) || strings.Contains(body, "<script") || strings.Contains(body, "http") {
		t.Fatalf("page: %s", body)
	}
}

func TestPagesRenderEveryAnswer(t *testing.T) {
	p, _ := NewPages()
	for name, page := range map[string]Page{
		"invalid": InvalidPage(), "expired": ExpiredPage(), "forbidden": ForbiddenPage(), "bad request": BadRequestPage(),
		"too large": TooLargePage(), "unavailable": UnavailablePage(), "failed": FailedPage(),
		"already done": AlreadyDonePage(""), "done": DonePage("Mark done", ""),
	} {
		out, err := p.Render(page)
		if err != nil || !strings.Contains(string(out), html.EscapeString(page.Heading)) || strings.Contains(string(out), "<form") {
			t.Errorf("%s: %v %s", name, err, out)
		}
	}
	out, _ := p.Render(DonePage("Approve", "https://taskify.example/t/1"))
	if !strings.Contains(string(out), `href="https://taskify.example/t/1" rel="noreferrer noopener"`) {
		t.Fatalf("view link: %s", out)
	}
	// A javascript: URL never becomes a link even if one got through.
	out, _ = p.Render(DonePage("Approve", "javascript:alert(1)"))
	if strings.Contains(string(out), `href="javascript:`) {
		t.Fatalf("unsafe link: %s", out)
	}
}
