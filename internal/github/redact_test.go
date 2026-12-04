package github

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

func TestRedactBody(t *testing.T) {
	const ghs = "ghs_16C7e42F292c6912E7710c838347Ae178B4a"
	const jwt = "eyJhbGciOiJSUzI1NiJ9.eyJpc3MiOiIxMjMifQ.c2lnbmF0dXJl"
	pem := "-----BEGIN RSA PRIVATE KEY-----\nMIIEowIBAAKCAQEAxyz\nabc\n-----END RSA PRIVATE KEY-----"
	cases := []struct {
		name string
		in   string
		gone []string // must not appear in the output
		kept []string // must still appear (the debugging value)
	}{
		{"installation token in json", `{"message":"oops","token":"` + ghs + `"}`, []string{ghs}, []string{"oops"}},
		{"token in text", "boom with " + ghs + " inside", []string{ghs}, []string{"boom with"}},
		{"app jwt", "bad credentials: " + jwt, []string{jwt, "eyJhbGci"}, []string{"bad credentials"}},
		{"authorization header echoed", "sent Authorization: Bearer abcdefghijklmnop1234", []string{"abcdefghijklmnop1234"}, []string{"sent"}},
		{"private key", "key was " + pem + " end", []string{"MIIEowIBAAKCAQEAxyz", "BEGIN RSA"}, []string{"key was", "end"}},
		{"long opaque run", "id " + strings.Repeat("A1b2C3d4", 8), []string{strings.Repeat("A1b2C3d4", 8)}, []string{"id"}},
		{"secret-named json keys", `{"password":"hunter2","client_secret":"s3cr3t","message":"kept"}`, []string{"hunter2", "s3cr3t"}, []string{"kept"}},
		{"plain error stays readable", `{"message":"Server Error","documentation_url":"https://docs.github.com/rest"}`, nil, []string{"Server Error", "docs.github.com"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := redactBody([]byte(c.in), 0)
			for _, g := range c.gone {
				if strings.Contains(got, g) {
					t.Errorf("%q still contains %q", got, g)
				}
			}
			for _, k := range c.kept {
				if !strings.Contains(got, k) {
					t.Errorf("%q lost %q", got, k)
				}
			}
		})
	}
}

// Redaction comes before the cut: a token that straddles the 200 byte limit
// must not leave its head behind.
func TestRedactBodyCutsAfterRedacting(t *testing.T) {
	const ghs = "ghs_16C7e42F292c6912E7710c838347Ae178B4a"
	in := strings.Repeat("x ", 97) + ghs + " tail"
	got := redactBody([]byte(in), 200)
	if strings.Contains(got, "ghs_") || strings.Contains(got, "16C7e42F") {
		t.Fatalf("the head of a token survived the cut: %q", got)
	}
	if len(got) > 203 {
		t.Fatalf("len = %d", len(got))
	}
}

func TestUnexpectedStatusErrorRedactsTheBody(t *testing.T) {
	const ghs = "ghs_16C7e42F292c6912E7710c838347Ae178B4a"
	client := newTestClient(t, func(req *http.Request) (*http.Response, error) {
		return mockJSONResponse(http.StatusInternalServerError, `{"message":"internal","token":"`+ghs+`"}`), nil
	})
	_, err := client.CreateEmptyRepo(context.Background(), "acme", "my-app", true)
	if err == nil {
		t.Fatal("expected an error")
	}
	if strings.Contains(err.Error(), ghs) {
		t.Fatalf("the error leaks a token: %v", err)
	}
	if !strings.Contains(err.Error(), "500") {
		t.Errorf("the error lost its status: %v", err)
	}
}
