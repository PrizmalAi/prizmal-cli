package envconfig

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"unicode"
)

// URLSource names where a base URL came from, so a refusal says which setting
// the operator has to fix. Each value is the spelling the CLI's own help and
// messages use for that source.
type URLSource string

const (
	// URLSourceFlag is the --url flag.
	URLSourceFlag URLSource = "--url"
	// URLSourceEnv is the environment variable named by EnvVar.
	URLSourceEnv URLSource = "$" + EnvVar
	// URLSourceConfig is the config file's base_url member.
	URLSourceConfig URLSource = "the config file's base_url"
)

// CheckBaseURL refuses a value that does not name a host the CLI can dial, and
// answers nil for one that does.
//
// Refusing is the point, and the alternative was worse: a value nobody could
// dial was replaced with DefaultURL after it had already outranked a valid
// $PRIZMAL_SWITCH_URL and config base_url, so a typo in --url sent the
// operator's key to the production Switch while they believed they had named
// another endpoint. The error names the source and quotes the value the
// operator typed, so the setting to fix is not something to guess at.
func CheckBaseURL(source URLSource, raw string) error {
	if _, err := parseBase(raw); err != nil {
		return fmt.Errorf("%s %q is not a usable Switch URL: %s. Name the scheme and host, like https://switch.example.com or http://localhost:8080", source, raw, err)
	}
	return nil
}

// CheckEnvBaseURL checks $PRIZMAL_SWITCH_URL. An unset or empty variable names
// no URL at all, which is how a shell carries an unset one; any other value,
// whitespace included, must be usable.
func CheckEnvBaseURL() error {
	raw := os.Getenv(EnvVar)
	if raw == "" {
		return nil
	}
	return CheckBaseURL(URLSourceEnv, raw)
}

// parseBase parses a Switch base URL. The error says why a value is unusable,
// in the words the refusal hands the operator; a nil error means the value is
// a URL this CLI can dial.
func parseBase(raw string) (*url.URL, error) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return nil, errors.New("it is empty")
	}
	// Checked before url.Parse, which rejects some of these with a message
	// about a control character and accepts the rest by escaping them.
	if strings.IndexFunc(value, unicode.IsSpace) >= 0 {
		return nil, errors.New("it contains whitespace")
	}
	u, err := url.Parse(value)
	if err != nil {
		return nil, fmt.Errorf("it does not parse as a URL: %v", err)
	}
	switch u.Scheme {
	case "":
		return nil, errors.New("it has no scheme")
	case "http", "https":
	default:
		return nil, fmt.Errorf("its scheme is %q, and only http and https are supported", u.Scheme)
	}
	if u.Hostname() == "" {
		return nil, errors.New("it has no host")
	}
	if port := u.Port(); port != "" {
		if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
			return nil, fmt.Errorf("its port %s is not between 1 and 65535", port)
		}
	}
	// A base is a prefix every endpoint path is appended to, so a query or
	// fragment would end up in front of /v1 and the rest of the path.
	// ForceQuery covers the bare "?" a value can end in: url.Parse keeps it
	// out of RawQuery, and it would turn /v1 into the request's query.
	if u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return nil, errors.New("it carries a query or fragment, which a base URL cannot hold")
	}
	return u, nil
}

// loopbackToLocalhost returns the base with 127.0.0.1 and 0.0.0.0 rewritten to
// localhost, the name a TLS-terminating Switch fronts.
func loopbackToLocalhost(u *url.URL) *url.URL {
	if u.Hostname() == "127.0.0.1" || u.Hostname() == "0.0.0.0" {
		clone := *u
		clone.Host = "localhost" + ":" + u.Port()
		return &clone
	}
	return u
}
