package osc7577

import (
	"crypto/rand"
	"fmt"
	"os"
	"runtime"
	"strings"
)

// TokenEnv is the environment variable that holds the token. A terminal
// supports the protocol if it is set.
const TokenEnv = "OSC7577_TOKEN"

// Token is the secret that a terminal shares with the programs in it. Packages
// such as fmt, log/slog and encoding/json do not show it, on its own or inside
// another value. The zero Token is not valid.
type Token struct {
	// A pointer, because fmt prints unexported fields of an outer struct
	// without calling String.
	secret *string
}

// NewToken returns a random token. Create one for each terminal, each time
// the terminal starts.
func NewToken() Token {
	s := rand.Text()
	return Token{&s}
}

// ParseToken checks that s is 22 to 64 characters of [A-Za-z0-9_-].
func ParseToken(s string) (Token, error) {
	if len(s) < 22 || len(s) > 64 {
		return Token{}, fmt.Errorf("osc7577: token is %d bytes, want 22 to 64", len(s))
	}
	for i := 0; i < len(s); i++ {
		if !isAlnum(s[i]) && s[i] != '_' && s[i] != '-' {
			return Token{}, fmt.Errorf("osc7577: token has a character outside [A-Za-z0-9_-] at byte %d", i)
		}
	}
	return Token{&s}, nil
}

// TakeToken reads the token from the environment and removes it from there,
// so that programs started later do not inherit it. It returns false when the
// terminal does not support the protocol.
func TakeToken() (Token, bool) {
	t, err := ParseToken(os.Getenv(TokenEnv))
	os.Unsetenv(TokenEnv)
	return t, err == nil
}

// Environ returns a copy of env in which TokenEnv is t, for the first process
// on a pseudo-terminal. A token that env already had is dropped.
func (t Token) Environ(env []string) []string {
	env = StripToken(env)
	if t.secret == nil {
		return env
	}
	return append(env, TokenEnv+"="+*t.secret)
}

// StripToken returns a copy of env without TokenEnv, for a program that is
// started with fewer rights or on another machine.
func StripToken(env []string) []string {
	// Never nil: exec.Cmd reads a nil Env as this process's environment,
	// which may still hold the token.
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		k, _, _ := strings.Cut(kv, "=")
		if k == TokenEnv || runtime.GOOS == "windows" && strings.EqualFold(k, TokenEnv) {
			continue
		}
		out = append(out, kv)
	}
	return out
}

// String returns a placeholder, never the token.
func (t Token) String() string { return "osc7577.Token(hidden)" }
