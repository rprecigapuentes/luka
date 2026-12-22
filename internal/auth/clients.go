package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/rprecigapuentes/luka/internal/store"
)

// claudeCallback is the one redirect URI claude.ai, Claude Desktop and the
// mobile apps use for custom connectors.
const claudeCallback = "https://claude.ai/api/mcp/auth_callback"

const maxRegisteredClients = 100

func isLoopbackHost(h string) bool {
	return h == "localhost" || h == "127.0.0.1" || h == "[::1]" || h == "::1"
}

// redirectAllowed is the allowlist: Claude's callback, or an http loopback URI
// (any port) for local clients such as Claude Code. Nothing else.
func redirectAllowed(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Fragment != "" || u.RawQuery != "" {
		return false
	}
	if raw == claudeCallback {
		return true
	}
	return u.Scheme == "http" && isLoopbackHost(u.Hostname()) && u.Path != ""
}

// redirectMatches compares a requested redirect URI with a registered one:
// exact, except that loopback URIs ignore the port.
func redirectMatches(registered, requested string) bool {
	if registered == requested {
		return true
	}
	r, err1 := url.Parse(registered)
	q, err2 := url.Parse(requested)
	if err1 != nil || err2 != nil {
		return false
	}
	return r.Scheme == "http" && q.Scheme == "http" && isLoopbackHost(r.Hostname()) &&
		r.Hostname() == q.Hostname() && r.Path == q.Path && q.RawQuery == "" && q.Fragment == "" && q.User == nil
}

// client is a resolved OAuth client.
type client struct {
	ID           string
	Host         string // shown on the consent page; for CIMD the host of the client_id URL
	Name         string
	RedirectURIs []string
}

func (c client) allows(redirect string) bool {
	if !redirectAllowed(redirect) {
		return false
	}
	for _, r := range c.RedirectURIs {
		if redirectMatches(r, redirect) {
			return true
		}
	}
	return false
}

var errClient = errors.New("unknown or invalid client")

func validCIMDURL(raw string) (*url.URL, bool) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.Fragment != "" ||
		u.Path == "" || u.Path == "/" || strings.Contains(u.Path, "/./") || strings.Contains(u.Path, "/../") {
		return nil, false
	}
	return u, true
}

// resolveClient finds the client for a client_id: a Client ID Metadata Document
// when it is an HTTPS URL, otherwise a registered client.
func (s *Server) resolveClient(ctx context.Context, id string) (client, error) {
	if strings.HasPrefix(id, "https://") || strings.HasPrefix(id, "http://") {
		u, ok := validCIMDURL(id)
		if !ok {
			return client{}, errClient
		}
		body, err := s.fetch(ctx, id)
		if err != nil {
			return client{}, fmt.Errorf("%w: %v", errClient, err)
		}
		var doc struct {
			ClientID     string   `json:"client_id"`
			ClientName   string   `json:"client_name"`
			RedirectURIs []string `json:"redirect_uris"`
			AuthMethod   string   `json:"token_endpoint_auth_method"`
		}
		if err := json.Unmarshal(body, &doc); err != nil || doc.ClientID != id {
			return client{}, errClient
		}
		if doc.AuthMethod != "" && doc.AuthMethod != "none" {
			return client{}, errClient
		}
		var uris []string
		for _, r := range doc.RedirectURIs {
			if redirectAllowed(r) {
				uris = append(uris, r)
			}
		}
		if len(uris) == 0 {
			return client{}, errClient
		}
		return client{ID: id, Host: u.Host, Name: doc.ClientName, RedirectURIs: uris}, nil
	}
	c, err := s.cfg.Store.OAuthClient(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return client{}, errClient
	}
	if err != nil {
		return client{}, err
	}
	return client{ID: c.ID, Host: "registered client", Name: c.Name, RedirectURIs: c.RedirectURIs}, nil
}
