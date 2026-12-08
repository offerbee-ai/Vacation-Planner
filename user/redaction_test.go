package user

import (
	"fmt"
	"strings"
	"testing"
)

// Log lines across the service print these values whole ("user view %+v").
// However one is formatted, the secret it carries must not be in the output.

var formatVerbs = []string{"%v", "%+v", "%#v", "%s", "%q"}

func assertNeverPrinted(t *testing.T, value any, secrets ...string) {
	t.Helper()
	for _, verb := range formatVerbs {
		// by value, by pointer, and nested in another struct, as log calls do
		for name, v := range map[string]any{
			"value":   value,
			"pointer": pointerTo(value),
			"nested":  struct{ Inner any }{value},
		} {
			out := fmt.Sprintf(verb, v)
			for _, secret := range secrets {
				if strings.Contains(out, secret) {
					t.Errorf("%s formatted with %s prints the secret: %s", name, verb, out)
				}
			}
		}
	}
}

func pointerTo(value any) any {
	switch v := value.(type) {
	case View:
		return &v
	case Credential:
		return &v
	case PasswordResetRequest:
		return &v
	}
	return value
}

func TestViewNeverPrintsItsPasswordHash(t *testing.T) {
	const hash = "$2a$10$uNXTkfPUoyLj7IIj2GWz1OrpUYwvSetryElmKmhzbZzKa.cDElxC6"
	view := View{ID: "u-1", Username: "ada", Email: "ada@example.com", Password: hash, UserLevel: LevelStringRegular}

	assertNeverPrinted(t, view, hash)

	// what makes the line useful for debugging is still there
	out := fmt.Sprintf("%+v", view)
	for _, want := range []string{"u-1", "ada", "ada@example.com", LevelStringRegular} {
		if !strings.Contains(out, want) {
			t.Errorf("%q is missing %q", out, want)
		}
	}
}

func TestViewSaysWhetherAPasswordIsSet(t *testing.T) {
	with := fmt.Sprintf("%v", View{ID: "u-1", Password: "hash"})
	without := fmt.Sprintf("%v", View{ID: "u-1"})
	if with == without {
		t.Errorf("a view with a password and one without print the same: %s", with)
	}
}

func TestCredentialNeverPrintsItsPassword(t *testing.T) {
	const password = "correct horse battery staple"
	assertNeverPrinted(t, Credential{Username: "ada", Email: "ada@example.com", Password: password}, password)
}

func TestPasswordResetRequestNeverPrintsItsSecrets(t *testing.T) {
	const password, code = "correct horse battery staple", "492817"
	assertNeverPrinted(t, PasswordResetRequest{Email: "ada@example.com", VerificationCode: code, NewPassword: password}, password, code)
}
