// Package ha is the hub's link to Home Assistant: the ha.service action and the entity list for the builder's picker.
// It talks to the Supervisor's core API inside the add-on, or to a fake on 127.0.0.1 in tests.
package ha

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/tudy/tuditek-hub/core/actions"
)

// allowed is the contract's list (contract/routines/README.md). Locks and alarm panels are never here.
var allowed = map[string]bool{
	"light": true, "scene": true, "switch": true, "fan": true, "media_player": true, "vacuum": true,
	"cover": true, "input_boolean": true, "script": true, "button": true, "climate": true,
}

const catalogTTL = 60 * time.Second

// Entity is one Home Assistant entity of an allowed domain, as the catalog lists it.
type Entity struct {
	EntityID string `json:"entityId"`
	Name     string `json:"name"`
	Domain   string `json:"domain"`
	Area     string `json:"area"` // shortcut: /api/states has no area and is always empty, upgrade when the picker groups by area
}

// Client calls Home Assistant's REST API with a bearer token.
type Client struct {
	base, token string
	hc          *http.Client
	now         func() time.Time

	mu      sync.Mutex
	cache   []Entity
	cacheAt time.Time
}

// New makes a client for base (for example http://supervisor/core/api) with its bearer token.
func New(base, token string) *Client {
	return &Client{base: strings.TrimRight(base, "/"), token: token, hc: &http.Client{Timeout: 10 * time.Second}, now: time.Now}
}

func (c *Client) do(method, path string, body any) ([]byte, error) {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, c.base+path, rd)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", "application/json")
	res, err := c.hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	out, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("home assistant answered %d", res.StatusCode)
	}
	return out, nil
}

// CallService runs domain.service on entityIDs with extra data (a JSON object, may be empty).
func (c *Client) CallService(domain, service string, entityIDs []string, data json.RawMessage) error {
	body := map[string]any{}
	if len(data) > 0 {
		if err := json.Unmarshal(data, &body); err != nil {
			return fmt.Errorf("data must be an object: %w", err)
		}
		if body == nil { // data was JSON null
			body = map[string]any{}
		}
	}
	if len(entityIDs) > 0 {
		body["entity_id"] = entityIDs
	}
	_, err := c.do("POST", "/services/"+url.PathEscape(domain)+"/"+url.PathEscape(service), body)
	return err
}

// Entities lists the entities of the allowed domains. The answer is cached for 60 seconds.
func (c *Client) Entities() ([]Entity, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cache != nil && c.now().Sub(c.cacheAt) < catalogTTL {
		return c.cache, nil
	}
	raw, err := c.do("GET", "/states", nil)
	if err != nil {
		return nil, err
	}
	var states []struct {
		EntityID   string `json:"entity_id"`
		Attributes struct {
			Name string `json:"friendly_name"`
		} `json:"attributes"`
	}
	if err := json.Unmarshal(raw, &states); err != nil {
		return nil, err
	}
	out := []Entity{}
	for _, s := range states {
		domain, _, ok := strings.Cut(s.EntityID, ".")
		if !ok || !allowed[domain] {
			continue
		}
		name := s.Attributes.Name
		if name == "" {
			name = s.EntityID
		}
		out = append(out, Entity{EntityID: s.EntityID, Name: name, Domain: domain})
	}
	c.cache, c.cacheAt = out, c.now()
	return out, nil
}

// Register adds the ha.service kind (hub, safe) and the entity list to the catalog.
func Register(reg *actions.Registry, c *Client) {
	reg.Register("ha.service", "hub", true, func(raw json.RawMessage) error {
		var a struct {
			Domain   string          `json:"domain"`
			Service  string          `json:"service"`
			EntityID []string        `json:"entityId"`
			Data     json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal(raw, &a); err != nil {
			return err
		}
		if !allowed[a.Domain] {
			return fmt.Errorf("domain %q is not allowed", a.Domain)
		}
		if a.Service == "" {
			return fmt.Errorf("service is required")
		}
		for _, id := range a.EntityID {
			if !strings.HasPrefix(id, a.Domain+".") {
				return fmt.Errorf("entity %q is not in domain %q", id, a.Domain)
			}
		}
		return c.CallService(a.Domain, a.Service, a.EntityID, a.Data)
	})
	reg.SetEntities(func() (any, error) { return c.Entities() })
}
