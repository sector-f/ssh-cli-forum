package app

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/sector-f/ssh-cli-forum/internal/service"
)

// typed returns a readLine that types the given lines and then reports the end
// of input, as Ctrl-D would.
func typed(lines ...string) func(string) (string, error) {
	return func(string) (string, error) {
		if len(lines) == 0 {
			return "", io.EOF
		}
		line := lines[0]
		lines = lines[1:]
		return line, nil
	}
}

// registrations records what signup asked to create.
type registrations struct {
	calls  [][2]string // username, invite code
	errors []error     // returned by the calls in order, or nil after the list is used up
}

func (r *registrations) register(username, inviteCode string) error {
	r.calls = append(r.calls, [2]string{username, inviteCode})
	if len(r.errors) < len(r.calls) {
		return nil
	}
	return r.errors[len(r.calls)-1]
}

func TestSignupCreatesTheAccountAndSaysHowToConnect(t *testing.T) {
	var out bytes.Buffer
	reg := &registrations{}
	if err := signup(typed("", "code1", "", "alice"), &out, reg.register); err != nil {
		t.Fatal(err)
	}
	if len(reg.calls) != 1 || reg.calls[0] != [2]string{"alice", "code1"} {
		t.Errorf("register calls = %v, want one for alice with code1", reg.calls)
	}
	want := "A username must be 3 to 20 characters long and can contain letters, digits, '_', and '-'.\n" +
		"Welcome, alice. To start, connect again as alice with the same SSH key.\n"
	if out.String() != want {
		t.Errorf("output = %q, want %q", out.String(), want)
	}
}

func TestSignupAsksAgainForABadUsername(t *testing.T) {
	var out bytes.Buffer
	reg := &registrations{}
	if err := signup(typed("code1", "ab", "bad name", "signup", "alice"), &out, reg.register); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{service.ErrUsernameTooShort.Error(), service.ErrUsernameInvalid.Error()} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output is missing %q:\n%s", want, out.String())
		}
	}
	if len(reg.calls) != 1 || reg.calls[0][0] != "alice" {
		t.Errorf("register calls = %v, want only alice", reg.calls)
	}
}

func TestSignupAsksAgainForATakenName(t *testing.T) {
	var out bytes.Buffer
	reg := &registrations{errors: []error{service.ErrUserExists}}
	if err := signup(typed("code1", "alice", "alicia"), &out, reg.register); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "That name is taken.\n") || !strings.Contains(out.String(), "Welcome, alicia.") {
		t.Errorf("output:\n%s", out.String())
	}
	if len(reg.calls) != 2 || reg.calls[1][1] != "code1" {
		t.Errorf("register calls = %v, want two with the same code", reg.calls)
	}
}

func TestSignupEndsOnAnyOtherRegistrationError(t *testing.T) {
	var out bytes.Buffer
	reg := &registrations{errors: []error{service.ErrInviteExpired}}
	err := signup(typed("code1", "alice", "alicia"), &out, reg.register)
	if !errors.Is(err, service.ErrInviteExpired) {
		t.Fatalf("error = %v, want %v", err, service.ErrInviteExpired)
	}
	if len(reg.calls) != 1 || strings.Contains(out.String(), "Welcome") {
		t.Errorf("signup went on after the error: calls %v, output %q", reg.calls, out.String())
	}
}

func TestSignupGivingUpPrintsNothing(t *testing.T) {
	for name, lines := range map[string][]string{
		"at the invite code": {},
		"at the username":    {"code1"},
	} {
		t.Run(name, func(t *testing.T) {
			var out bytes.Buffer
			reg := &registrations{}
			err := signup(typed(lines...), &out, reg.register)
			if !errors.Is(err, errSignupAborted) {
				t.Fatalf("error = %v, want errSignupAborted", err)
			}
			if len(reg.calls) != 0 {
				t.Errorf("register was called: %v", reg.calls)
			}
			if strings.Contains(out.String(), "Welcome") || strings.Contains(out.String(), "Error") {
				t.Errorf("output = %q", out.String())
			}
		})
	}
}
